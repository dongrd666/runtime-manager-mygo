package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- 远程版本索引 ----------
//
// JDK : Eclipse Adoptium (Temurin) 官方 API，下载链在 GitHub，
//       国内直连常失败 → 自动改写 gh-proxy 镜像。
// Node: npmmirror（阿里）镜像的 node dist 索引，官方 nodejs.org 兜底。

const (
	temurinReleasesAPI = "https://api.adoptium.net/v3/info/available_releases"
	ghProxyPrefix      = "https://gh-proxy.com/"
	nodeMirrorBase     = "https://registry.npmmirror.com/-/binary/node/"
	nodeOfficialBase   = "https://nodejs.org/dist/"
)

// RemoteVersion 一个可下载的远程版本。
type RemoteVersion struct {
	Version   string `json:"version"`   // 展示与安装用版本号
	LTS       bool   `json:"lts"`       // 是否 LTS
	Date      string `json:"date"`      // 发布日期（YYYY-MM-DD，取不到为空）
	Installed bool   `json:"installed"` // 本地账本是否已有（Java 按大版本匹配）
}

// RemoteList 远程版本列表查询结果。
type RemoteList struct {
	OK       bool            `json:"ok"`
	Error    string          `json:"error"`
	Hint     string          `json:"hint"` // 失败时给用户的下一步建议（代理/PAC 等），成功为空
	Versions []RemoteVersion `json:"versions"`
}

// httpGet 带超时的 GET，返回响应体（限制最大体积防御异常响应）。
func httpGet(url string, timeout time.Duration, maxSize int64) ([]byte, error) {
	client := &http.Client{Timeout: timeout, Transport: sharedTransport()}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxSize))
}

// mirrorCandidates 为下载 URL 生成候选地址列表：
// GitHub 链接国内直连常失败，镜像优先、原始地址兜底；其他站点原样返回。
func mirrorCandidates(u string) []string {
	if strings.HasPrefix(u, "https://github.com/") {
		return []string{ghProxyPrefix + u, u}
	}
	return []string{u}
}

// ---------- Java（Eclipse Temurin） ----------

// javaIndexTimeout Temurin 索引请求超时：该站点时好时坏，卡 20s 不如快速失败走缓存/重试提示。
const javaIndexTimeout = 8 * time.Second

// javaDateBudget 各大版本发布日期并发查询的总时限：日期只是锦上添花，
// 到点未归的结果直接放弃（留空），绝不拖住整个列表。
const javaDateBudget = 6 * time.Second

// ListRemoteJava 获取 Temurin 可下载的 JDK 大版本列表。
func ListRemoteJava() RemoteList {
	body, err := httpGet(temurinReleasesAPI, javaIndexTimeout, 1<<20)
	if err != nil {
		return RemoteList{OK: false, Error: "Temurin 索引获取失败: " + err.Error()}
	}
	var idx struct {
		AvailableReleases    []int `json:"available_releases"`
		AvailableLTSReleases []int `json:"available_lts_releases"`
	}
	if err := json.Unmarshal(body, &idx); err != nil {
		return RemoteList{OK: false, Error: "Temurin 索引解析失败: " + err.Error()}
	}
	lts := make(map[int]bool)
	for _, v := range idx.AvailableLTSReleases {
		lts[v] = true
	}
	seen := make(map[int]bool)
	list := RemoteList{OK: true}
	ledger, _ := LoadLedger()
	for _, v := range idx.AvailableReleases {
		if v == 0 || seen[v] {
			continue
		}
		seen[v] = true
		list.Versions = append(list.Versions, RemoteVersion{
			Version:   strconv.Itoa(v),
			LTS:       lts[v],
			Installed: ledgerHasJavaMajor(ledger, v),
		})
	}
	sort.Slice(list.Versions, func(i, j int) bool {
		a, _ := strconv.Atoi(list.Versions[i].Version)
		b, _ := strconv.Atoi(list.Versions[j].Version)
		return a > b
	})

	// 并发拉取各大版本最新 GA 的发布日期；总时限 javaDateBudget，超时缺的日期留空。
	// 结果经缓冲 channel 回传而不是各协程直接写列表：超时返回后协程仍在跑，
	// 直写会与序列化产生数据竞争。限制并发 6：大版本多时一次性打 30 个请求容易被接口限流。
	type dateResult struct {
		idx  int
		date string
	}
	dates := make(chan dateResult, len(list.Versions))
	sem := make(chan struct{}, 6)
	for i := range list.Versions {
		go func(i int) {
			sem <- struct{}{}
			defer func() { <-sem }()
			dates <- dateResult{idx: i, date: fetchJavaReleaseDate(list.Versions[i].Version)}
		}(i)
	}
collect:
	for n := 0; n < len(list.Versions); n++ {
		select {
		case d := <-dates:
			list.Versions[d.idx].Date = d.date
		case <-time.After(javaDateBudget):
			logf("Java 发布日期查询超过总时限 %s，剩余版本日期留空", javaDateBudget)
			break collect
		}
	}
	if len(list.Versions) == 0 {
		list.OK = false
		list.Error = "Temurin 索引为空"
	}
	return list
}

// ledgerHasJavaMajor 账本中是否存在该大版本的 JDK（21 → 命中 21.0.12；
// 8 → 命中官方写法 1.8.0_504，规则与 versionMatchesMajor 单一来源）。
func ledgerHasJavaMajor(l *Ledger, major int) bool {
	if l == nil {
		return false
	}
	prefix := strconv.Itoa(major)
	for _, e := range l.Java {
		if e.Version == prefix || versionMatchesMajor(e.Version, prefix) {
			return true
		}
	}
	return false
}

// javaAsset Temurin 某大版本最新 GA 包的下载信息。
type javaAsset struct {
	Version  string // 如 21.0.12.1+1
	FileName string // zip 文件名
	URL      string // GitHub 原始下载地址
	SHA256   string
	Size     int64
}

// javaReleaseInfo 某大版本最新 GA 的完整信息（下载包 + 发布日期）。
type javaReleaseInfo struct {
	Date  string
	Asset javaAsset
	Err   error
}

type javaInfoCacheEntry struct {
	info javaReleaseInfo
	at   time.Time
}

var (
	javaInfoMu    sync.Mutex
	javaInfoCache = map[string]javaInfoCacheEntry{}
)

// javaInfoTTL 同一大版本信息复用时长：列表查询与随后的下载共用一次请求
// （原先列表查日期 1 次、下载查资产 1 次，同一 API 被打两遍）。
const javaInfoTTL = 10 * time.Minute

// fetchJavaReleaseInfo 拉取某大版本最新 GA 的资产与发布日期（一次请求，带会话内缓存）。
func fetchJavaReleaseInfo(feature string) javaReleaseInfo {
	if !safeVersion.MatchString(feature) {
		return javaReleaseInfo{Err: fmt.Errorf("版本号不合法: %s", feature)}
	}
	javaInfoMu.Lock()
	if e, ok := javaInfoCache[feature]; ok && time.Since(e.at) < javaInfoTTL {
		javaInfoMu.Unlock()
		return e.info
	}
	javaInfoMu.Unlock()

	info := fetchJavaReleaseInfoRemote(feature)
	if info.Err == nil {
		javaInfoMu.Lock()
		javaInfoCache[feature] = javaInfoCacheEntry{info: info, at: time.Now()}
		javaInfoMu.Unlock()
	}
	return info
}

// fetchJavaReleaseInfoRemote 真正请求 Temurin 资产接口，一次拿全日期与下载包。
func fetchJavaReleaseInfoRemote(feature string) javaReleaseInfo {
	u := fmt.Sprintf("https://api.adoptium.net/v3/assets/feature_releases/%s/ga?architecture=x64&image_type=jdk&os=windows&vendor=eclipse&page_size=1", feature)
	body, err := httpGet(u, 20*time.Second, 4<<20)
	if err != nil {
		return javaReleaseInfo{Err: fmt.Errorf("Temurin 资产查询失败: %w", err)}
	}
	var releases []struct {
		ReleaseName string `json:"release_name"`
		Timestamp   string `json:"timestamp"` // 如 2026-08-19T12:10:19Z
		Binaries    []struct {
			Package struct {
				Name     string `json:"name"`
				Link     string `json:"link"`
				Checksum string `json:"checksum"`
				Size     int64  `json:"size"`
			} `json:"package"`
		} `json:"binaries"`
	}
	if err := json.Unmarshal(body, &releases); err != nil {
		return javaReleaseInfo{Err: fmt.Errorf("Temurin 资产解析失败: %w", err)}
	}
	if len(releases) == 0 {
		return javaReleaseInfo{Err: fmt.Errorf("Temurin 未提供该版本的 windows-x64 zip 包")}
	}
	info := javaReleaseInfo{}
	if len(releases[0].Timestamp) >= 10 {
		info.Date = releases[0].Timestamp[:10]
	}
	// 资产缺失不算致命：列表只需要日期，下载侧会再校验一次
	if len(releases[0].Binaries) > 0 {
		p := releases[0].Binaries[0].Package
		if p.Link != "" && p.Name != "" {
			info.Asset = javaAsset{
				Version:  normalizeJavaRelease(releases[0].ReleaseName),
				FileName: p.Name,
				URL:      p.Link,
				SHA256:   p.Checksum,
				Size:     p.Size,
			}
		}
	}
	return info
}

// jdk8ReleaseRe Temurin 对 JDK 8 沿用的老式发布名（jdk8u504-b01）。
var jdk8ReleaseRe = regexp.MustCompile(`^jdk8u(\d+)(?:-b\d+)?$`)

// normalizeJavaRelease 把 Temurin release_name 规范化为登记版本号：
// jdk-21.0.4+7 → 21.0.4+7（安装侧再截 +build 后缀）；
// jdk8u504-b01 → 1.8.0_504（Java 官方对 8 的写法，与「添加已有版本」
// 探测 java -version 得到的 1.8.0_x 保持一致，列表显示不再突兀）。
func normalizeJavaRelease(releaseName string) string {
	if m := jdk8ReleaseRe.FindStringSubmatch(releaseName); m != nil {
		return "1.8.0_" + m[1]
	}
	return strings.TrimPrefix(releaseName, "jdk-")
}

// fetchJavaAsset 查询指定大版本最新 GA 的 windows-x64 zip 包信息。
func fetchJavaAsset(feature string) (javaAsset, error) {
	info := fetchJavaReleaseInfo(feature)
	if info.Err != nil {
		return javaAsset{}, info.Err
	}
	if info.Asset.FileName == "" {
		return javaAsset{}, fmt.Errorf("Temurin 未提供该版本的 windows-x64 zip 包")
	}
	return info.Asset, nil
}

// fetchJavaReleaseDate 查询指定大版本最新 GA 的发布日期（YYYY-MM-DD）；失败返回空串。
func fetchJavaReleaseDate(feature string) string {
	return fetchJavaReleaseInfo(feature).Date
}

// ---------- Node（npmmirror / nodejs.org） ----------

// ListRemoteNode 获取可下载的 Node 版本列表（npmmirror 索引，官方兜底）。
func ListRemoteNode() RemoteList {
	var body []byte
	var err error
	body, err = httpGet(nodeMirrorBase+"index.json", 20*time.Second, 8<<20)
	if err != nil {
		body, err = httpGet(nodeOfficialBase+"index.json", 25*time.Second, 8<<20)
		if err != nil {
			return RemoteList{OK: false, Error: "Node 索引获取失败: " + err.Error()}
		}
	}
	var entries []struct {
		Version string          `json:"version"`
		Date    string          `json:"date"`
		Files   []string        `json:"files"`
		LTS     json.RawMessage `json:"lts"`
	}
	if err := json.Unmarshal(body, &entries); err != nil {
		return RemoteList{OK: false, Error: "Node 索引解析失败: " + err.Error()}
	}
	ledger, _ := LoadLedger()
	list := RemoteList{OK: true}
	for _, e := range entries {
		ver := strings.TrimPrefix(e.Version, "v")
		if ver == "" || !hasWinX64Zip(e.Files) {
			continue
		}
		lts := string(e.LTS) != "false" && e.LTS != nil // lts 字段为字符串代号或 false
		installed := false
		if ledger != nil {
			_, installed = ledger.FindEntry("node", ver)
		}
		list.Versions = append(list.Versions, RemoteVersion{Version: ver, LTS: lts, Date: e.Date, Installed: installed})
		if len(list.Versions) >= 120 { // 控制列表长度，太老的版本没有展示价值
			break
		}
	}
	if len(list.Versions) == 0 {
		list.OK = false
		list.Error = "Node 索引中没有 win-x64 可下载版本"
	}
	return list
}

func hasWinX64Zip(files []string) bool {
	for _, f := range files {
		if f == "win-x64-zip" {
			return true
		}
	}
	return false
}

// nodeDownloadURL Node zip 下载地址（镜像优先，官方兜底）。
func nodeDownloadURL(ver string) []string {
	name := fmt.Sprintf("node-v%s-win-x64.zip", ver)
	return []string{nodeMirrorBase + "v" + ver + "/" + name, nodeOfficialBase + "v" + ver + "/" + name}
}

// nodeSHA256 从 SHASUMS256.txt 里取指定 zip 的校验和（取不到返回空串=跳过校验）。
func nodeSHA256(urls []string, ver string) string {
	name := fmt.Sprintf("node-v%s-win-x64.zip", ver)
	for _, u := range urls {
		base := strings.TrimSuffix(u, name)
		body, err := httpGet(base+"SHASUMS256.txt", 15*time.Second, 1<<20)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(body), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[1] == name {
				return fields[0]
			}
		}
	}
	return ""
}

// ---------- Go（google.cn 镜像优先，go.dev 官方兜底） ----------

const (
	goDlMirrorBase   = "https://golang.google.cn/dl/"
	goDlOfficialBase = "https://dl.google.com/go/"
)

// goFile Go 发行版 JSON 中我们关心的 windows-amd64 zip 文件。
type goFile struct {
	Filename string `json:"filename"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Kind     string `json:"kind"`
	SHA256   string `json:"sha256"`
}

// goDistEntry go.dev/dl/?mode=json 的一个版本条目。
type goDistEntry struct {
	Version string   `json:"version"` // 如 go1.23.4
	Stable  bool     `json:"stable"`
	Files   []goFile `json:"files"`
}

// fetchGoIndex 拉取 Go 官方发行版索引（镜像优先，官方兜底）。
func fetchGoIndex() ([]goDistEntry, error) {
	var lastErr error
	for _, u := range []string{goDlMirrorBase + "?mode=json", "https://go.dev/dl/?mode=json"} {
		body, err := httpGet(u, 20*time.Second, 8<<20)
		if err != nil {
			lastErr = err
			continue
		}
		var entries []goDistEntry
		if err := json.Unmarshal(body, &entries); err != nil {
			lastErr = fmt.Errorf("Go 索引解析失败: %w", err)
			continue
		}
		if len(entries) == 0 {
			lastErr = fmt.Errorf("Go 索引为空")
			continue
		}
		return entries, nil
	}
	return nil, fmt.Errorf("Go 索引获取失败: %v", lastErr)
}

// goWinZip 取某版本的 windows-amd64 zip 文件信息。
func goWinZip(e goDistEntry) (goFile, bool) {
	for _, f := range e.Files {
		if f.OS == "windows" && f.Arch == "amd64" && f.Kind == "archive" {
			return f, true
		}
	}
	return goFile{}, false
}

// ListRemoteGo 获取可下载的 Go 版本列表（仅 stable，最新 60 个）。
func ListRemoteGo() RemoteList {
	entries, err := fetchGoIndex()
	if err != nil {
		return RemoteList{OK: false, Error: err.Error()}
	}
	ledger, _ := LoadLedger()
	list := RemoteList{OK: true}
	for _, e := range entries {
		ver := strings.TrimPrefix(e.Version, "go")
		if !e.Stable || !safeVersion.MatchString(ver) { // 跳过 rc/devel 等
			continue
		}
		if _, ok := goWinZip(e); !ok {
			continue
		}
		installed := false
		if ledger != nil {
			_, installed = ledger.FindEntry("go", ver)
		}
		list.Versions = append(list.Versions, RemoteVersion{Version: ver, Installed: installed})
		if len(list.Versions) >= 60 { // 只展示近期版本
			break
		}
	}
	if len(list.Versions) == 0 {
		list.OK = false
		list.Error = "Go 索引中没有可下载版本"
	}
	return list
}

// goDownloadURLs Go zip 下载地址（国内镜像优先，官方兜底）。
func goDownloadURLs(ver string) []string {
	name := fmt.Sprintf("go%s.windows-amd64.zip", ver)
	return []string{goDlMirrorBase + name, goDlOfficialBase + name}
}

// goSHA256 从发行版索引取指定版本 zip 的校验和（取不到返回空串=跳过校验）。
func goSHA256(ver string) string {
	entries, err := fetchGoIndex()
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.Version == "go"+ver {
			if f, ok := goWinZip(e); ok {
				return f.SHA256
			}
		}
	}
	return ""
}

// ---------- Python（npmmirror 目录索引，python.org ftp 兜底） ----------

const (
	pyMirrorBase   = "https://registry.npmmirror.com/-/binary/python/"
	pyOfficialBase = "https://www.python.org/ftp/python/"
)

// pyRelease 官方正式版本号（x.y.z，排除 rc/alpha/beta/自由线程等变体）。
var pyRelease = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)

// pyVer 已解析的 Python 版本号（按 major.minor.patch 排序用）。
type pyVer struct {
	major, minor, patch int
	str                 string
	date                string
}

// pyArtifact 某版本实际可下载的 Windows x64 发行物。
type pyArtifact struct {
	Name string // 文件名（含扩展名）
	Kind string // "zip"=新版可携带 zip（3.16+ 官方发行物）| "exe"=旧版图形安装器
}

// pyParseDate 把 npmmirror 索引日期（如 "13-Oct-2026 08:15:37.325"）转 YYYY-MM-DD；失败返回空串。
func pyParseDate(s string) string {
	datePart := strings.Fields(s)
	if len(datePart) == 0 {
		return ""
	}
	t, err := time.Parse("02-Jan-2006", datePart[0])
	if err != nil {
		return ""
	}
	return t.Format("2006-01-02")
}

// pyProbeMaxBack 每个 minor 最多向下探测的补丁版本数：官方在维护后期常发 source-only
// 安全版（如 3.13.18 只有源码包，成品在更早的 3.13.12），需从新到旧找到真有 Windows 成品的版本。
const pyProbeMaxBack = 14

// pyMinMinor 提供下载的最老 3.x minor：更低版本已全面停维且多为 source-only，无下载价值。
const pyMinMinor = 9

// ListRemotePython 获取可下载的 Python 版本列表：每个 minor 列出最新一个
// 真有 Windows x64 成品（zip 或 exe）的版本；列表顺序按 minor 降序。
func ListRemotePython() RemoteList {
	body, err := httpGet(pyMirrorBase, 20*time.Second, 8<<20)
	if err != nil {
		return RemoteList{OK: false, Error: "Python 索引获取失败: " + err.Error()}
	}
	var entries []struct {
		Name string `json:"name"` // 目录条目，如 "3.12.7/"
		Date string `json:"date"` // 近似发布日期（目录最后修改）
	}
	if err := json.Unmarshal(body, &entries); err != nil {
		return RemoteList{OK: false, Error: "Python 索引解析失败: " + err.Error()}
	}
	// 全部正式版本按 minor 分组，组内补丁号降序
	byMinor := map[[2]int][]pyVer{}
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name, "/")
		if !pyRelease.MatchString(name) || !safeVersion.MatchString(name) {
			continue
		}
		v := pyVer{str: name}
		fmt.Sscanf(name, "%d.%d.%d", &v.major, &v.minor, &v.patch)
		v.date = pyParseDate(e.Date)
		key := [2]int{v.major, v.minor}
		byMinor[key] = append(byMinor[key], v)
	}
	for k := range byMinor {
		s := byMinor[k]
		sort.Slice(s, func(i, j int) bool { return s[i].patch > s[j].patch })
	}
	// 组按 major.minor 降序，保证输出顺序确定
	keys := make([][2]int, 0, len(byMinor))
	for k, s := range byMinor {
		if len(s) == 0 {
			continue
		}
		if s[0].major > 3 || (s[0].major == 3 && s[0].minor >= pyMinMinor) {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] > keys[j][0]
		}
		return keys[i][1] > keys[j][1]
	})
	// 并发：每个 minor 从新到旧下行探测，命中即停
	type probeRes struct {
		ver pyVer
		ok  bool
	}
	res := make([]probeRes, len(keys))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i, k := range keys {
		wg.Add(1)
		go func(i int, k [2]int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			cands := byMinor[k]
			if len(cands) > pyProbeMaxBack {
				cands = cands[:pyProbeMaxBack]
			}
			for _, v := range cands {
				if _, ok := probePythonArtifact(v.str); ok {
					res[i] = probeRes{ver: v, ok: true}
					return
				}
			}
		}(i, k)
	}
	wg.Wait()
	ledger, _ := LoadLedger()
	list := RemoteList{OK: true}
	for _, p := range res {
		if !p.ok {
			continue
		}
		installed := false
		if ledger != nil {
			_, installed = ledger.FindEntry("python", p.ver.str)
		}
		list.Versions = append(list.Versions, RemoteVersion{Version: p.ver.str, Date: p.ver.date, Installed: installed})
	}
	if len(list.Versions) == 0 {
		list.OK = false
		list.Error = "Python 索引中没有可下载版本"
	}
	return list
}

// probePythonArtifact HEAD 探测（不拉包体）版本目录里真实存在的 Windows x64 成品；
// zip 优先（可携带直解），exe（旧版安装器）兜底。npmmirror 对不存在文件返回 404，判定可靠。
func probePythonArtifact(ver string) (pyArtifact, bool) {
	zipName := fmt.Sprintf("python-%s-amd64.zip", ver)
	if httpHead(pyMirrorBase+ver+"/"+zipName, 10*time.Second) {
		return pyArtifact{Name: zipName, Kind: "zip"}, true
	}
	exeName := fmt.Sprintf("python-%s-amd64.exe", ver)
	if httpHead(pyMirrorBase+ver+"/"+exeName, 10*time.Second) {
		return pyArtifact{Name: exeName, Kind: "exe"}, true
	}
	return pyArtifact{}, false
}

// httpHead 发送 HEAD 请求，报告目标是否存在（HTTP 200）。
func httpHead(url string, timeout time.Duration) bool {
	req, err := http.NewRequest(http.MethodHead, url, nil)
	if err != nil {
		return false
	}
	client := &http.Client{Timeout: timeout, Transport: sharedTransport()}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// pythonDownloadURLs 成品下载地址（镜像优先，官方兜底）。
func pythonDownloadURLs(ver, name string) []string {
	return []string{pyMirrorBase + ver + "/" + name, pyOfficialBase + ver + "/" + name}
}

// pythonSHA256 取成品校验和：zip 查官方 windows-<ver>.json（install manager 索引），
// exe 读同名 .sha256 文件；取不到返回空串=跳过校验。
func pythonSHA256(ver, name string) string {
	if strings.HasSuffix(name, ".zip") {
		return pythonZipSHA256(ver)
	}
	for _, base := range []string{pyMirrorBase + ver + "/", pyOfficialBase + ver + "/"} {
		body, err := httpGet(base+name+".sha256", 15*time.Second, 1<<10)
		if err != nil {
			continue
		}
		if f := strings.Fields(string(body)); len(f) >= 1 && len(f[0]) == 64 {
			return strings.ToLower(f[0])
		}
	}
	return ""
}

// pythonZipSHA256 从官方 windows-<ver>.json 找 pythoncore-<major>.<minor>-64 条目的 SHA256。
func pythonZipSHA256(ver string) string {
	var major, minor int
	fmt.Sscanf(ver, "%d.%d", &major, &minor)
	wname := fmt.Sprintf("windows-%s.json", ver)
	var wj struct {
		Versions []struct {
			ID   string `json:"id"`
			Hash struct {
				SHA256 string `json:"sha256"`
			} `json:"hash"`
		} `json:"versions"`
	}
	for _, base := range []string{pyMirrorBase + ver + "/", pyOfficialBase + ver + "/"} {
		body, err := httpGet(base+wname, 15*time.Second, 1<<20)
		if err != nil {
			continue
		}
		if err := json.Unmarshal(body, &wj); err != nil {
			continue
		}
		want := fmt.Sprintf("pythoncore-%d.%d-64", major, minor)
		for _, v := range wj.Versions {
			if v.ID == want && len(v.Hash.SHA256) == 64 {
				return strings.ToLower(v.Hash.SHA256)
			}
		}
	}
	return ""
}

// ---------- Rust（官方 dist 清单，rsproxy.cn 镜像优先） ----------

const (
	rustOfficialBase = "https://static.rust-lang.org/dist/"
	rustMirrorBase   = "https://rsproxy.cn/dist/"
	// rustTarget 官方 Windows x64 目标三元组（MSVC 工具链）。
	rustTarget = "x86_64-pc-windows-msvc"
)

// rustVersion 严格 semver 三段（Rust stable 恒为 x.y.z）。
var rustVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// rustPackages 工具链组件清单：官方按组件分包发行，各自剥掉顶层包裹目录后
// 解压合并到同一目录，即得标准工具链布局（rust-std 提供本目标平台标准库）。
// 清单里 clippy/rustfmt 段名带 -preview 后缀；rust-src 与平台无关（段内是带引号的通配 "*"）。
// optional=true 的组件缺包/不可用时跳过并记日志，不阻塞核心工具链安装。
type rustPkg struct {
	name     string // 清单段名：pkg.<name>.target.*
	target   string // 目标三元组；rust-src 为带引号通配 "*"
	optional bool
}

var rustPackages = []rustPkg{
	{name: "rustc", target: rustTarget},
	{name: "cargo", target: rustTarget},
	{name: "rust-std", target: rustTarget},
	{name: "clippy-preview", target: rustTarget, optional: true},
	{name: "rustfmt-preview", target: rustTarget, optional: true},
	{name: "rust-src", target: `"*"`, optional: true},
}

// rustProbeMinors 列表覆盖最近的 minor 个数。
const rustProbeMinors = 12

// rustProbeMaxPatch 每个 minor 向下探测补丁号的上限：官方补丁发行极稀疏；
// 个别安全补丁版（如 1.80.2）未发布 channel 清单文件，此时回退到更早补丁版，可接受。
const rustProbeMaxPatch = 5

// rustChannelURLs 清单文件候选地址（镜像优先，官方兜底）。
func rustChannelURLs(file string) []string {
	return []string{rustMirrorBase + file, rustOfficialBase + file}
}

// rustFetchChannel 拉取 dist 清单（TOML 文本），镜像与官方依次尝试。
func rustFetchChannel(file string) (string, error) {
	var lastErr error
	for _, u := range rustChannelURLs(file) {
		body, err := httpGet(u, 20*time.Second, 4<<20)
		if err == nil {
			return string(body), nil
		}
		lastErr = err
	}
	return "", lastErr
}

// rustHeadChannel HEAD 探测某版本清单是否存在（存在=有可下载发行物）。
func rustHeadChannel(file string) bool {
	for _, u := range rustChannelURLs(file) {
		if httpHead(u, 10*time.Second) {
			return true
		}
	}
	return false
}

// rustSectionVal 提取 TOML 清单里 [section] 段内某顶层键的值（目标段均为扁平 key = "value"）。
func rustSectionVal(content, section, key string) string {
	i := strings.Index(content, "["+section+"]")
	if i < 0 {
		return ""
	}
	rest := content[i:]
	if j := strings.Index(rest, "\n["); j >= 0 {
		rest = rest[:j] // 段终止于下一个段头
	}
	m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + ` = "([^"]*)"`).FindStringSubmatch(rest)
	if m == nil {
		return ""
	}
	return m[1]
}

// ListRemoteRust 获取可下载的 Rust 版本列表：读 channel-rust-stable.toml 得当前 stable，
// 再对最近若干 minor 各自从新补丁向下 HEAD 探测，列出最新一个真有清单的版本。
func ListRemoteRust() RemoteList {
	body, err := rustFetchChannel("channel-rust-stable.toml")
	if err != nil {
		return RemoteList{OK: false, Error: "Rust 索引获取失败: " + err.Error()}
	}
	ver := rustSectionVal(body, "pkg.rust", "version") // 形如 "1.99.1 (58cf8f9c3 2026-10-13)"
	m := regexp.MustCompile(`\d+\.\d+\.\d+`).FindString(ver)
	if m == "" {
		return RemoteList{OK: false, Error: "Rust 索引中未解析出当前 stable 版本号"}
	}
	var major, minor, patch int
	fmt.Sscanf(m, "%d.%d.%d", &major, &minor, &patch)
	count := rustProbeMinors
	if minor+1 < count {
		count = minor + 1
	}
	type probeRes struct {
		ver string
		ok  bool
	}
	out := make([]probeRes, count)
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		startPatch := rustProbeMaxPatch
		if i == 0 {
			startPatch = patch // 最新 minor 从当前 stable 补丁往下探
		}
		wg.Add(1)
		go func(i, minorV, startPatch int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			for k := startPatch; k >= 0; k-- {
				v := fmt.Sprintf("%d.%d.%d", major, minorV, k)
				if rustHeadChannel("channel-rust-" + v + ".toml") {
					out[i] = probeRes{ver: v, ok: true}
					return
				}
			}
		}(i, minor-i, startPatch)
	}
	wg.Wait()
	ledger, _ := LoadLedger()
	list := RemoteList{OK: true}
	for _, p := range out {
		if !p.ok {
			continue
		}
		installed := false
		if ledger != nil {
			_, installed = ledger.FindEntry("rust", p.ver)
		}
		list.Versions = append(list.Versions, RemoteVersion{Version: p.ver, Installed: installed})
	}
	if len(list.Versions) == 0 {
		list.OK = false
		list.Error = "Rust 索引中没有可下载版本"
	}
	return list
}

// rustFile 工具链单件包（下载地址 + 官方 SHA256 + 文件名）。
type rustFile struct {
	URL    string
	SHA256 string
	Name   string
}

// rustFetchBundle 解析指定版本清单，取 rustPackages 各组件的下载地址与校验和
// （核心三件套缺一即报错；可选组件缺失只跳过）。
func rustFetchBundle(ver string) ([]rustFile, error) {
	body, err := rustFetchChannel("channel-rust-" + ver + ".toml")
	if err != nil {
		return nil, fmt.Errorf("Rust 版本清单获取失败: %w", err)
	}
	var files []rustFile
	for _, p := range rustPackages {
		section := "pkg." + p.name + ".target." + p.target
		u := rustSectionVal(body, section, "url")
		if u == "" {
			if p.optional {
				logf("Rust %s 清单中无可用 %s 包，跳过该组件", ver, p.name)
				continue
			}
			return nil, fmt.Errorf("版本 %s 无 Windows x64（%s）%s 包", ver, rustTarget, p.name)
		}
		files = append(files, rustFile{
			URL:    u,
			SHA256: rustSectionVal(body, section, "hash"),
			Name:   u[strings.LastIndex(u, "/")+1:],
		})
	}
	return files, nil
}

// rustURLCandidates 成品包下载候选地址：官方绝对 URL 改写为镜像前缀优先，原地址兜底。
func rustURLCandidates(u string) []string {
	if strings.HasPrefix(u, rustOfficialBase) {
		return []string{rustMirrorBase + strings.TrimPrefix(u, rustOfficialBase), u}
	}
	return []string{u}
}
