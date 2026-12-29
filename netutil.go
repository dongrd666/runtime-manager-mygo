package main

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows/registry"
)

// ---------- 远程列表会话内缓存 ----------

// remoteCacheTTL 列表缓存有效期：同一次运行中反复切页签不再重复打接口，
// 点「刷新列表」传 force=true 可绕过。
const remoteCacheTTL = 10 * time.Minute

type remoteCacheEntry struct {
	list RemoteList
	at   time.Time
}

var (
	remoteCacheMu sync.Mutex
	remoteCache   = map[string]remoteCacheEntry{}
)

// cachedRemote 缓存某分区的远程列表；失败结果不缓存（下一次自动重试）。
func cachedRemote(kind string, force bool, fetch func() RemoteList) RemoteList {
	remoteCacheMu.Lock()
	if !force {
		if e, ok := remoteCache[kind]; ok && time.Since(e.at) < remoteCacheTTL {
			remoteCacheMu.Unlock()
			logf("远程列表命中缓存: %s（%d 个版本）", kind, len(e.list.Versions))
			return e.list
		}
	}
	remoteCacheMu.Unlock()

	list := fetch()
	if list.OK {
		remoteCacheMu.Lock()
		remoteCache[kind] = remoteCacheEntry{list: list, at: time.Now()}
		remoteCacheMu.Unlock()
	}
	return list
}

// ---------- 系统代理（WinINET 设置） ----------

// systemProxyURL 读取 Windows「Internet 选项 → 连接 → 局域网设置」里的代理。
// ProxyServer 可能是 "host:port"，也可能是 "http=host:port;https=host:port" 形式。
// 返回可直接交给 url.Parse 的地址；未启用/读取失败返回空串。
func systemProxyURL() string {
	key, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	enable, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil || enable == 0 {
		return ""
	}
	server, _, err := key.GetStringValue("ProxyServer")
	if err != nil {
		return ""
	}
	server = strings.TrimSpace(server)
	if server == "" {
		return ""
	}
	// 分协议写法：优先 https、其次 http，都没有则取第一项
	if strings.Contains(server, "=") {
		byScheme := map[string]string{}
		var first string
		for _, part := range strings.Split(server, ";") {
			kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
			if len(kv) != 2 {
				continue
			}
			scheme, addr := strings.ToLower(strings.TrimSpace(kv[0])), strings.TrimSpace(kv[1])
			if addr == "" {
				continue
			}
			if first == "" {
				first = addr
			}
			byScheme[scheme] = addr
		}
		switch {
		case byScheme["https"] != "":
			server = byScheme["https"]
		case byScheme["http"] != "":
			server = byScheme["http"]
		default:
			server = first
		}
	}
	if server == "" {
		return ""
	}
	if !strings.Contains(server, "://") {
		server = "http://" + server
	}
	return server
}

// pacURL 返回「Internet 选项 → 局域网设置 → 自动配置脚本」的 AutoConfigURL。
// 本程序不会执行 PAC 脚本（需要解析 JS 规则），只用它给出诊断提示：
// 公司网络常用 PAC 下发代理，Go 的 HTTP 客户端直连会全线超时。
func pacURL() string {
	key, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	pac, _, err := key.GetStringValue("AutoConfigURL")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(pac)
}

var (
	transportOnce sync.Once
	httpTransport http.RoundTripper
)

// sharedTransport 全局 HTTP Transport：环境变量代理优先，未设置时用 Windows 系统代理兜底。
// 公司网络里系统代理开着、但没设 HTTP_PROXY 时，之前所有列表请求都会直连失败。
func sharedTransport() http.RoundTripper {
	transportOnce.Do(func() {
		base, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			httpTransport = http.DefaultTransport
			return
		}
		tr := base.Clone()
		if p := systemProxyURL(); p != "" {
			if proxyURL, err := url.Parse(p); err == nil {
				tr.Proxy = func(req *http.Request) (*url.URL, error) {
					if envURL, err := http.ProxyFromEnvironment(req); err == nil && envURL != nil {
						return envURL, nil // 环境变量显式配置时以它为准
					}
					return proxyURL, nil
				}
				logf("已启用系统代理: %s", redactURL(proxyURL))
			} else {
				logf("系统代理地址无法解析，已忽略: %v", err)
			}
		}
		httpTransport = tr
	})
	return httpTransport
}

// redactURL 日志里隐去代理账号密码。
func redactURL(u *url.URL) string {
	if u.User == nil {
		return u.String()
	}
	c := *u
	c.User = url.User("***")
	return c.String()
}

// proxyEnvHint 用户排障提示：远程列表失败时说明网络环境的可能成因（进界面失败区）。
func proxyEnvHint() string {
	if os.Getenv("HTTPS_PROXY") != "" || os.Getenv("HTTP_PROXY") != "" {
		return ""
	}
	if systemProxyURL() != "" {
		return ""
	}
	if pac := pacURL(); pac != "" {
		return "检测到 PAC 自动代理脚本（" + pac + "）：本程序无法自动执行 PAC 规则，" +
			"请设置环境变量 HTTPS_PROXY 指向实际代理服务器后重启本程序"
	}
	return "未检测到系统代理或环境变量代理：若本机需要代理才能访问外网，请设置 HTTPS_PROXY 或开启系统代理"
}
