package main

import (
	"testing"
	"time"
)

// 测速结果构造器：统一带上 ok 与速度，便于表格化断言。
func probe(ok bool, speed int64) probeResult {
	return probeResult{ok: ok, speed: speed}
}

// freshProbe 带当前时间戳的测速结果（probeWinner 只认 TTL 内的缓存）。
func freshProbe(ok bool, speed int64) probeResult {
	r := probe(ok, speed)
	r.at = time.Now()
	return r
}

// TestProbeWinner 外链优先源标记：仅当两侧都有 TTL 内且可达的缓存才判定。
func TestProbeWinner(t *testing.T) {
	const a, b = "https://mirror.example", "https://official.example"
	cases := []struct {
		name       string
		ra, rb     probeResult
		hasA, hasB bool
		want       int
	}{
		{"镜像更快", freshProbe(true, 5<<20), freshProbe(true, 1<<20), true, true, 1},
		{"官方更快", freshProbe(true, 1<<20), freshProbe(true, 5<<20), true, true, 2},
		{"镜像不可达则官方胜", freshProbe(false, 0), freshProbe(true, 1<<20), true, true, 2},
		{"缺缓存不判定", probeResult{}, freshProbe(true, 1<<20), false, true, 0},
		{"过期缓存不判定", probeResult{ok: true, speed: 9 << 20}, freshProbe(true, 1<<20), true, true, 0},
	}
	for _, c := range cases {
		mirrorProbeMu.Lock()
		mirrorProbes = map[string]probeResult{}
		if c.hasA {
			mirrorProbes[a] = c.ra
		}
		if c.hasB {
			mirrorProbes[b] = c.rb
		}
		mirrorProbeMu.Unlock()
		if got := probeWinner(a, b); got != c.want {
			t.Errorf("%s: probeWinner = %d, want %d", c.name, got, c.want)
		}
	}
	mirrorProbeMu.Lock()
	mirrorProbes = map[string]probeResult{}
	mirrorProbeMu.Unlock()
}

func TestHostKey(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://registry.npmmirror.com/-/binary/node/v22.20.0/node.zip", "https://registry.npmmirror.com"},
		{"https://nodejs.org/dist/v22.20.0/node.zip", "https://nodejs.org"},
		{"https://rsproxy.cn/dist/rustc-1.99.0.tar.gz", "https://rsproxy.cn"},
		{"not a url", "not a url"},
	}
	for _, c := range cases {
		if got := hostKey(c.in); got != c.want {
			t.Errorf("hostKey(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSortCandidates(t *testing.T) {
	mirror := "https://registry.npmmirror.com/node.zip"
	official := "https://nodejs.org/node.zip"

	cases := []struct {
		name       string
		candidates []string
		scores     map[string]probeResult
		want       []string
	}{
		{
			name:       "镜像更快则镜像在前",
			candidates: []string{mirror, official},
			scores:     map[string]probeResult{"https://registry.npmmirror.com": probe(true, 5<<20), "https://nodejs.org": probe(true, 200<<10)},
			want:       []string{mirror, official},
		},
		{
			name:       "官方更快则官方在前",
			candidates: []string{mirror, official},
			scores:     map[string]probeResult{"https://registry.npmmirror.com": probe(true, 50<<10), "https://nodejs.org": probe(true, 4<<20)},
			want:       []string{official, mirror},
		},
		{
			name:       "不可达的一律垫底",
			candidates: []string{mirror, official},
			scores:     map[string]probeResult{"https://registry.npmmirror.com": probe(false, 0), "https://nodejs.org": probe(true, 100<<10)},
			want:       []string{official, mirror},
		},
		{
			name:       "全部不可达保持原顺序",
			candidates: []string{mirror, official},
			scores:     map[string]probeResult{"https://registry.npmmirror.com": probe(false, 0), "https://nodejs.org": probe(false, 0)},
			want:       []string{mirror, official},
		},
		{
			name:       "无测速结果保持原顺序",
			candidates: []string{mirror, official},
			scores:     map[string]probeResult{},
			want:       []string{mirror, official},
		},
		{
			name:       "三个候选按速度降序",
			candidates: []string{mirror, official, "https://golang.google.cn/x.zip"},
			scores: map[string]probeResult{
				"https://registry.npmmirror.com": probe(true, 1<<20),
				"https://nodejs.org":             probe(true, 3<<20),
				"https://golang.google.cn":       probe(true, 2<<20),
			},
			want: []string{official, "https://golang.google.cn/x.zip", mirror},
		},
	}

	for _, c := range cases {
		got := sortCandidates(c.candidates, c.scores, hostKey)
		if len(got) != len(c.want) {
			t.Fatalf("%s: 长度 %d != %d", c.name, len(got), len(c.want))
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: 第 %d 位 = %q, want %q", c.name, i, got[i], c.want[i])
			}
		}
	}
}

func TestRankCandidatesSingle(t *testing.T) {
	in := []string{"https://nodejs.org/dist/v22.20.0/node.zip"}
	got := rankCandidates(in)
	if len(got) != 1 || got[0] != in[0] {
		t.Fatalf("单候选应原样返回，got=%v", got)
	}
}
