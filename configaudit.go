package main

// 工具配置文件体检（第②层覆盖）。
// 环境变量层已由自动接管与目录配置卡覆盖，但多数工具还有自己的 rc/config 文件
// 保存路径配置（.npmrc 的 cache、pip.ini 的 cache-dir、go.env 的 GOPATH…）。
// 这类文件若停留在旧值（被环境变量遮蔽的死配置）或指向已删除的旧路径，一旦某进程
// 拿不到环境变量（GUI 子进程清理环境、计划任务、其他用户），旧路径就会死灰复燃。
//
// 设计约束：
//   - 探测只读；修正按登记表逐条执行，绝不整文件重写——只替换目标键所在行的值片段
//     或删除该行，保留其余字节原样（注释、顺序、行尾风格、编码均不受扰）；
//   - 写回前把原文备份为 <文件>.bak-switch，出错可人工还原；
//   - 期望值取对应目录组（dirGroups）环境变量生效值；无环境变量目标且目录已不存在时，
//     可按组默认子目录重建（relocate）或删除该行让工具回退默认（remove）。

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ConfigIssue 体检发现的一个路径问题（随扫描结果下发前端）。
type ConfigIssue struct {
	ID       string `json:"id"`       // 唯一标识：文件路径|键名（FixConfigIssue 入参）
	Tool     string `json:"tool"`     // 工具显示名（npm / pip / Go…）
	File     string `json:"file"`     // 配置文件绝对路径
	Key      string `json:"key"`      // 配置键（XML 为元素名）
	Current  string `json:"current"`  // 配置文件里写的路径（已展开 %VAR%）
	Expected string `json:"expected"` // 期望值（环境变量生效值），空=无环境变量目标
	Problem  string `json:"problem"`  // mismatch=与环境变量不一致（被遮蔽的旧值）| dead=指向不存在的目录
	Fix      string `json:"fix"`      // update=更新为环境变量值 | relocate=重建到规范目录 | remove=删除该配置行 | 空=仅报告
}

// auditRule 一处可体检配置的登记项。
type auditRule struct {
	Tool      string   // 工具显示名
	Files     []string // 候选配置文件路径，取第一个存在的
	Style     string   // 解析风格：npmrc | ini | toml | yarnrc | xml
	Section   string   // ini 节名 / toml 表名（空=顶层）
	Key       string   // 配置键或 XML 元素名
	GroupID   string   // 关联 dirGroups 组 ID：其环境变量生效值即期望值（空=无期望值）
	Removable bool     // dead 且无期望值时，是否允许删除该行/重建目录修正（false=仅报告）
}

// buildAuditRules 汇总全部登记项。只登记「值是目录路径」的键；
// 镜像源、证书、token 等内容型配置不在体检范围。
func buildAuditRules() []auditRule {
	home, _ := os.UserHomeDir()
	appdata := os.Getenv("APPDATA")
	var rules []auditRule
	if home != "" {
		npmrc := filepath.Join(home, ".npmrc")
		rules = append(rules,
			auditRule{Tool: "npm", Files: []string{npmrc}, Style: "npmrc", Key: "cache", GroupID: "npm-cache", Removable: true},
			auditRule{Tool: "npm", Files: []string{npmrc}, Style: "npmrc", Key: "prefix", GroupID: "npm-prefix", Removable: true},
			auditRule{Tool: "pnpm", Files: []string{npmrc}, Style: "npmrc", Key: "store-dir", GroupID: "pnpm-store", Removable: true},
			auditRule{Tool: "yarn", Files: []string{filepath.Join(home, ".yarnrc")}, Style: "yarnrc", Key: "cache-folder", GroupID: "yarn-cache", Removable: true},
			auditRule{Tool: "yarn", Files: []string{filepath.Join(home, ".yarnrc")}, Style: "yarnrc", Key: "global-folder", GroupID: "yarn-global", Removable: true},
			auditRule{Tool: "pip", Files: []string{filepath.Join(home, ".config", "pip", "pip.ini")}, Style: "ini", Section: "global", Key: "cache-dir", GroupID: "pip-cache", Removable: true},
			auditRule{Tool: "uv", Files: []string{filepath.Join(home, ".config", "uv", "uv.toml")}, Style: "toml", Key: "cache-dir", GroupID: "uv-cache", Removable: true},
			auditRule{Tool: "uv", Files: []string{filepath.Join(home, ".config", "uv", "uv.toml")}, Style: "toml", Key: "python-install-dir", GroupID: "uv-python", Removable: true},
			auditRule{Tool: "Maven", Files: []string{filepath.Join(home, ".m2", "settings.xml")}, Style: "xml", Key: "localRepository", Removable: false},
		)
	}
	if appdata != "" {
		rules = append(rules,
			auditRule{Tool: "pip", Files: []string{filepath.Join(appdata, "pip", "pip.ini")}, Style: "ini", Section: "global", Key: "cache-dir", GroupID: "pip-cache", Removable: true},
			auditRule{Tool: "Go", Files: []string{filepath.Join(appdata, "go.env")}, Style: "npmrc", Key: "GOPATH", GroupID: "go-mod", Removable: true},
			auditRule{Tool: "Go", Files: []string{filepath.Join(appdata, "go.env")}, Style: "npmrc", Key: "GOCACHE", GroupID: "go-cache", Removable: true},
			auditRule{Tool: "uv", Files: []string{filepath.Join(appdata, "uv", "uv.toml")}, Style: "toml", Key: "cache-dir", GroupID: "uv-cache", Removable: true},
			auditRule{Tool: "uv", Files: []string{filepath.Join(appdata, "uv", "uv.toml")}, Style: "toml", Key: "python-install-dir", GroupID: "uv-python", Removable: true},
		)
	}
	// cargo 的 config 在 CARGO_HOME 下（持久化环境变量优先，其次用户目录默认位置）
	var cargoRoots []string
	if v := lookupEnvRegAny("User", "CARGO_HOME"); v != "" {
		cargoRoots = append(cargoRoots, v)
	} else if v := lookupEnvRegAny("Machine", "CARGO_HOME"); v != "" {
		cargoRoots = append(cargoRoots, v)
	}
	if home != "" {
		cargoRoots = append(cargoRoots, filepath.Join(home, ".cargo"))
	}
	for _, root := range cargoRoots {
		rules = append(rules,
			auditRule{Tool: "Cargo", Files: []string{filepath.Join(root, "config.toml"), filepath.Join(root, "config")},
				Style: "toml", Section: "build", Key: "target-dir", Removable: true},
		)
	}
	return rules
}

// envExpectedForGroup 某目录组当前的环境变量生效值（用户级 > 机器级），空=未设置。
func envExpectedForGroup(id string) string {
	g := findDirGroup(id)
	if g == nil {
		return ""
	}
	if v := lookupEnvRegAny("User", g.EnvRead...); v != "" {
		return v
	}
	return lookupEnvRegAny("Machine", g.EnvRead...)
}

// auditConfigFiles 对全部登记位置做只读体检。
func auditConfigFiles() []ConfigIssue {
	var out []ConfigIssue
	for _, r := range buildAuditRules() {
		file := firstExisting(r.Files)
		if file == "" {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		issue, ok := checkRule(data, r, file)
		if ok {
			out = append(out, issue)
		}
	}
	return out
}

// checkRule 对单个文件按规则判读一处配置值，返回问题与是否构成问题。
func checkRule(data []byte, r auditRule, file string) (ConfigIssue, bool) {
	loc, found := lookupKV(data, r)
	if !found {
		return ConfigIssue{}, false
	}
	rawVal := loc.value
	if (r.Style == "toml" || r.Style == "yarnrc") && loc.quote == `"` {
		rawVal = strings.ReplaceAll(rawVal, `\\`, `\`) // toml/yarnrc 双引号串内的转义反斜杠还原
	}
	v := expandPercent(rawVal)
	if v == "" || strings.ContainsRune(v, '%') || !filepath.IsAbs(v) {
		return ConfigIssue{}, false // 相对路径/未展开变量等无法核验的值跳过
	}
	expected := ""
	if r.GroupID != "" {
		expected = envExpectedForGroup(r.GroupID)
	}
	issue := ConfigIssue{
		ID: file + "|" + r.Key, Tool: r.Tool, File: file, Key: r.Key,
		Current: v, Expected: expected,
	}
	switch {
	case expected != "" && !samePath(expected, v):
		// 环境变量正在生效，rc 里是遮蔽的旧值——环境变量一旦缺位立即复燃
		issue.Problem = "mismatch"
		issue.Fix = "update"
	case expected == "" && !pathExists(v):
		issue.Problem = "dead"
		g := findDirGroup(r.GroupID)
		switch {
		case !r.Removable:
			issue.Fix = "" // 仅报告（如 Maven 本地仓库：删行会换默认位置，须用户自行决定）
		case g != nil && g.Sub != "":
			issue.Fix = "relocate"
		default:
			issue.Fix = "remove"
		}
	default:
		return ConfigIssue{}, false
	}
	return issue, true
}

// pathExists 目录/文件存在性（Stat 成功即存在）。
func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// firstExisting 返回第一个存在于磁盘的路径，全不存在返回空串。
func firstExisting(paths []string) string {
	for _, p := range paths {
		if p != "" {
			if _, err := os.Lstat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

// expandPercent 展开 %VAR% 风格引用（rc/ini 文件常见写法），未知变量原样保留。
func expandPercent(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '%' {
			if j := strings.IndexByte(s[i+1:], '%'); j >= 0 {
				name := s[i+1 : i+1+j]
				if isEnvName(name) {
					if val := os.Getenv(name); val != "" {
						b.WriteString(val)
						i += 2 + j
						continue
					}
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// isEnvName 变量名字符白名单（字母数字下划线）。
func isEnvName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// ---------- 定位与解析（字节级，供探测与修正共用） ----------

// kvLoc 目标键在文件字节流中的位置。
type kvLoc struct {
	lineStart, lineEnd   int    // 整行字节区间（lineEnd 含行尾符）
	valueStart, valueEnd int    // 值片段字节区间（已去引号）
	quote                string // 值原本的引号（"" / " / '），空=无引号
	value                string // 解析出的原始值（未展开 %VAR%）
}

// scanLines 按行遍历字节数据：start/end 为整行字节边界（end 含 EOL），
// contentEnd 为剔除行尾符后的内容末尾。fn 返回 false 停止遍历。
func scanLines(data []byte, fn func(start, end, contentEnd int, line string) bool) {
	pos := 0
	for pos < len(data) {
		nl := bytes.IndexByte(data[pos:], '\n')
		var end, contentEnd int
		if nl < 0 {
			end, contentEnd = len(data), len(data)
		} else {
			end = pos + nl + 1
			contentEnd = pos + nl
			if contentEnd > pos && data[contentEnd-1] == '\r' {
				contentEnd--
			}
		}
		if !fn(pos, end, contentEnd, string(data[pos:contentEnd])) {
			return
		}
		pos = end
	}
}

// lookupKV 在文件内容中定位规则目标键的值。xml 走正则，其余按行解析。
func lookupKV(data []byte, r auditRule) (kvLoc, bool) {
	if r.Style == "xml" {
		return lookupXMLValue(data, r.Key)
	}
	inSection := r.Section == "" // 顶层键：npmrc/yarnrc 恒真；ini/toml 看节/表头切换
	var res kvLoc
	found := false
	scanLines(data, func(start, end, contentEnd int, line string) bool {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, ";") {
			return true
		}
		if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
			name := strings.TrimSpace(s[1 : len(s)-1])
			inSection = strings.EqualFold(name, r.Section)
			return true
		}
		if !inSection {
			return true
		}
		var key, raw string
		switch r.Style {
		case "yarnrc": // yarn 1.x：key "value"
			i := strings.IndexAny(s, " \t")
			if i < 0 {
				return true
			}
			key, raw = s[:i], s[i+1:]
		default: // npmrc / ini / toml：key = value
			eq := strings.IndexByte(s, '=')
			if eq < 0 {
				return true
			}
			key, raw = s[:eq], s[eq+1:]
		}
		if !strings.EqualFold(strings.TrimSpace(key), r.Key) {
			return true
		}
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return true
		}
		// 值在行内的字节定位：raw 必为行内容（剔除行尾空白后）的后缀
		body := strings.TrimRight(line, " \t")
		rel := strings.LastIndex(body, raw)
		if rel < 0 {
			return true
		}
		vs, ve := start+rel, start+len(body)
		quote := ""
		if len(raw) >= 2 && (raw[0] == '"' || raw[0] == '\'') && raw[len(raw)-1] == raw[0] {
			quote = raw[:1]
			vs++
			ve--
			raw = raw[1 : len(raw)-1]
		}
		res = kvLoc{lineStart: start, lineEnd: end, valueStart: vs, valueEnd: ve, quote: quote, value: raw}
		found = true
		return false
	})
	return res, found
}

// lookupXMLValue 定位 <key>value</key> 形式的第一个匹配（仅报告用途，不支持修正写回）。
func lookupXMLValue(data []byte, key string) (kvLoc, bool) {
	open := "<" + key + ">"
	close := "</" + key + ">"
	i := bytes.Index(data, []byte(open))
	if i < 0 {
		return kvLoc{}, false
	}
	vs := i + len(open)
	ve := bytes.Index(data[vs:], []byte(close))
	if ve < 0 {
		return kvLoc{}, false
	}
	ve += vs
	value := strings.TrimSpace(string(data[vs:ve]))
	var loc kvLoc
	scanLines(data, func(start, end, contentEnd int, line string) bool {
		if start <= vs && end >= ve {
			loc = kvLoc{lineStart: start, lineEnd: end, valueStart: vs, valueEnd: ve, value: value}
			return false
		}
		return true
	})
	loc.value = value
	return loc, true
}

// ---------- 修正 ----------

// FixConfigIssue 修正一条体检问题（字节级原位改写/删行，写前备份 .bak-switch）。
// id 为 ConfigIssue.ID（"文件路径|键名"）。返回空 Detail 以外为结果说明。
func (a *App) FixConfigIssue(id string) SwitchResult {
	file, key, ok := strings.Cut(id, "|") // Windows 路径不含 '|'，切分安全
	if !ok || file == "" || key == "" {
		return SwitchResult{Detail: "无效的问题标识"}
	}
	var rule *auditRule
	rules := buildAuditRules()
	for i := range rules {
		r := &rules[i]
		if !strings.EqualFold(r.Key, key) {
			continue
		}
		for _, f := range r.Files {
			if strings.EqualFold(f, file) {
				rule = r
				break
			}
		}
		if rule != nil {
			break
		}
	}
	if rule == nil {
		return SwitchResult{Detail: "未知的配置项: " + id}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return SwitchResult{Detail: "读取配置文件失败: " + err.Error()}
	}
	issue, still := checkRule(data, *rule, file)
	if !still {
		logf("配置体检修正落空: %s [%s] 问题已不存在", file, key)
		return SwitchResult{Detail: "该问题已不存在（配置可能已被修改），请重新扫描"}
	}
	if issue.Fix == "" {
		return SwitchResult{Detail: "该项不支持自动修正，请手动编辑: " + file}
	}
	loc, found := lookupKV(data, *rule)
	if !found {
		logf("配置体检修正落空: %s [%s] 未能定位键", file, key)
		return SwitchResult{Detail: "未能在文件中定位该键，请重新扫描"}
	}

	var newData []byte
	var detail string
	switch issue.Fix {
	case "update", "relocate":
		target := issue.Expected
		if issue.Fix == "relocate" {
			g := findDirGroup(rule.GroupID)
			if g == nil || g.Sub == "" {
				return SwitchResult{Detail: "缺少重建目标，请手动处理"}
			}
			target = a.DefaultDirRoot() + `\` + g.Sub
			if err := os.MkdirAll(target, 0o755); err != nil {
				return SwitchResult{Detail: "创建目录失败: " + err.Error()}
			}
		}
		newData = replaceValue(data, *rule, loc, target)
		verb := map[string]string{"update": "已更新为环境变量值", "relocate": "已重建到规范目录"}[issue.Fix]
		detail = fmt.Sprintf("%s %s → %s", rule.Key, verb, target)
	case "remove":
		newData = append(append([]byte{}, data[:loc.lineStart]...), data[loc.lineEnd:]...)
		detail = "已删除配置行 " + rule.Key
	default:
		return SwitchResult{Detail: "未知修正方式: " + issue.Fix}
	}

	// 备份原文（覆盖式，始终保存本次修改前的内容）
	if err := os.WriteFile(file+".bak-switch", data, 0o644); err != nil {
		return SwitchResult{Detail: "写备份失败，未做修改: " + err.Error()}
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(file); err == nil {
		mode = fi.Mode()
	}
	if err := os.WriteFile(file, newData, mode); err != nil {
		return SwitchResult{Detail: "写回失败: " + err.Error()}
	}
	logf("配置体检修正: %s [%s] %s（备份 %s.bak-switch）", file, rule.Tool, detail, file)
	return SwitchResult{OK: true, Detail: detail}
}

// replaceValue 用 target 替换 loc 标记的值片段，保留引号风格；
// toml/yarnrc 双引号串按 JSON/TOML 规则转义反斜杠（单引号是字面量串不转义，
// yarnrc 无引号裸值按字面量处理同样不转义）。
func replaceValue(data []byte, r auditRule, loc kvLoc, target string) []byte {
	lit := target
	if (r.Style == "toml" && loc.quote != `'`) || (r.Style == "yarnrc" && loc.quote == `"`) {
		lit = strings.ReplaceAll(lit, `\`, `\\`)
	}
	out := make([]byte, 0, len(data)+len(lit))
	out = append(out, data[:loc.valueStart]...)
	if loc.quote == "" && r.Style == "toml" {
		out = append(out, '"')
		out = append(out, lit...)
		out = append(out, '"')
	} else {
		out = append(out, lit...)
	}
	out = append(out, data[loc.valueEnd:]...)
	return out
}
