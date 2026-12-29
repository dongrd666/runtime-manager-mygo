package main

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- 镜像测速 ----------
//
// 同一个发行包往往有多个候选地址（npmmirror / nodejs.org、golang.google.cn / dl.google.com、
// rsproxy / static.rust-lang.org、gh-proxy / GitHub）。旧实现固定按硬编码顺序尝试，遇到
// 「镜像活着但很慢」时会把几分钟耗在一条慢链路上。这里在真正下载前并发探测各候选地址的
// 实际吞吐，把最快的排在最前；其余仍按速度降序兜底，全部探测失败则退回原始顺序。

const (
	// mirrorProbeBytes 单次探测读取的字节数：足以区分百 KB/s 与数 MB/s。
	mirrorProbeBytes = 256 << 10
	// mirrorProbeTimeout 单次探测上限：测速只是排序手段，不能比下载本身还久。
	mirrorProbeTimeout = 3 * time.Second
	// mirrorProbeTTL 同一 host 测速结果的复用时长：Rust 一次装 6 个组件包，只探测一轮。
	mirrorProbeTTL = 30 * time.Minute
)

// probeResult 单个候选地址的测速结果。
type probeResult struct {
	ok    bool  // 是否可达
	speed int64 // 实测吞吐（字节/秒）
	at    time.Time
}

var (
	mirrorProbeMu sync.Mutex
	mirrorProbes  = map[string]probeResult{}
)

// probeWinner 按现有测速缓存比较两个下载 host：第一个更快返回 1，
// 第二个更快返回 2；任一侧缺少有效缓存（或都不可达）返回 0=无法判定。
// 仅供展示用（版本仓库外链标记当前优先源），不影响下载排序逻辑。
func probeWinner(a, b string) int {
	mirrorProbeMu.Lock()
	defer mirrorProbeMu.Unlock()
	ra, rb := mirrorProbes[a], mirrorProbes[b]
	// 任一侧无缓存或已过期则不判定（零值时间的 Since 必然超 TTL）
	if time.Since(ra.at) > mirrorProbeTTL || time.Since(rb.at) > mirrorProbeTTL {
		return 0
	}
	switch {
	case ra.ok && rb.ok: // 都可达：比吞吐
		if ra.speed >= rb.speed {
			return 1
		}
		return 2
	case ra.ok: // 一侧探测失败：下载会兜底到另一侧，标记随之倾斜
		return 1
	case rb.ok:
		return 2
	}
	return 0
}

// hostKey 取候选地址的 scheme://host 作为测速缓存键（同 host 的不同文件共用探测结果）。
func hostKey(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return rawURL
	}
	return u.Scheme + "://" + u.Host
}

// probeMirror 实测单个地址的下载吞吐：带 Range 的短请求读 256 KB 即停。
// 不支持 Range 的站点会返回 200 全量响应，同样只读前 256 KB。
func probeMirror(rawURL string) (int64, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), mirrorProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, false
	}
	req.Header.Set("Range", "bytes=0-262143")
	client := &http.Client{Transport: sharedTransport()}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return 0, false
	}
	n, _ := io.CopyN(io.Discard, resp.Body, mirrorProbeBytes)
	if n == 0 {
		return 0, false
	}
	elapsed := time.Since(start).Seconds()
	if elapsed <= 0 {
		elapsed = 0.001
	}
	return int64(float64(n) / elapsed), true
}

// rankCandidates 按实测速度重排候选下载地址：可达的在前且越快越前，
// 不可达/未探测的按原始顺序垫底。候选不足两个时原样返回（零开销）。
func rankCandidates(candidates []string) []string {
	if len(candidates) < 2 {
		return candidates
	}

	// 1) 先取仍有效的缓存结果，收集需要探测的 host。
	scores := make(map[string]probeResult, len(candidates))
	var pendingHosts []string
	pendingSeen := make(map[string]bool, len(candidates))
	hostTarget := make(map[string]string, len(candidates))

	mirrorProbeMu.Lock()
	for _, c := range candidates {
		h := hostKey(c)
		if _, ok := hostTarget[h]; !ok {
			hostTarget[h] = c
		}
		if r, ok := mirrorProbes[h]; ok && time.Since(r.at) < mirrorProbeTTL {
			scores[h] = r
			continue
		}
		if !pendingSeen[h] {
			pendingSeen[h] = true
			pendingHosts = append(pendingHosts, h)
		}
	}
	mirrorProbeMu.Unlock()

	// 2) 并发探测未缓存的 host。
	if len(pendingHosts) > 0 {
		var mu sync.Mutex
		var wg sync.WaitGroup
		fresh := make(map[string]probeResult, len(pendingHosts))
		for _, h := range pendingHosts {
			wg.Add(1)
			go func(h string) {
				defer wg.Done()
				speed, ok := probeMirror(hostTarget[h])
				r := probeResult{ok: ok, speed: speed, at: time.Now()}
				mu.Lock()
				fresh[h] = r
				mu.Unlock()
				if ok {
					logf("镜像测速: %s 可达 %s", h, humanSpeed(speed))
				} else {
					logf("镜像测速: %s 不可达，候选降级", h)
				}
			}(h)
		}
		wg.Wait()

		mirrorProbeMu.Lock()
		for h, r := range fresh {
			mirrorProbes[h] = r
			scores[h] = r
		}
		mirrorProbeMu.Unlock()
	}

	// 3) 按 host 得分重排；未探测到的 host 视为不可用。
	ranked := sortCandidates(candidates, scores, hostKey)
	logf("镜像选择: %s（候选 %s）", hostKey(ranked[0]), strings.Join(ranked, " | "))
	return ranked
}

// sortCandidates 纯排序逻辑（独立成函数便于单测）：
// 可达优先，其次速度降序，其余保持原始相对顺序。
func sortCandidates(candidates []string, scores map[string]probeResult, key func(string) string) []string {
	out := make([]string, len(candidates))
	copy(out, candidates)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := scores[key(out[i])], scores[key(out[j])]
		if a.ok != b.ok {
			return a.ok
		}
		if !a.ok {
			return false // 都不可达：保持原顺序
		}
		return a.speed > b.speed
	})
	return out
}

// humanSpeed 把字节/秒转成人话，日志用。
func humanSpeed(bps int64) string {
	switch {
	case bps >= 1<<20:
		return fmtSpeed(float64(bps)/(1<<20)) + " MB/s"
	case bps >= 1<<10:
		return fmtSpeed(float64(bps)/(1<<10)) + " KB/s"
	default:
		return fmtSpeed(float64(bps)) + " B/s"
	}
}

// fmtSpeed 保留一位小数的速度格式化。
func fmtSpeed(v float64) string {
	return strconv.FormatFloat(v, 'f', 1, 64)
}
