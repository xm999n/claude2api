package service

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/fhttp/cookiejar"
	tlsclient "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"

	"claude2api/internal/config"
)

// claude.ai 前端每次发布都会更换构建信息，硬编码的 client-sha 会在上游更新后
// 变成过期值。这里从首页的 signin-facts JSON 里读取当前值，并缓存起来供请求头
// 使用；抓取失败时保留上一次成功的值，绝不阻塞业务请求。
const (
	claudeFactsURL = claudeAIBaseURL + "/"

	// 上游抓取超时。首页体积约 600KB，正常几百毫秒内返回。
	claudeFactsTimeout = 20 * time.Second
	// 抓取失败后的重试间隔。
	claudeFactsRetryInterval = 2 * time.Minute
	// 抓取成功后的刷新间隔。上游一天内通常不会频繁发布。
	claudeFactsRefreshInterval = 6 * time.Hour
	// 首次启动时最多重试几次，Cloudflare 挑战有概率性放行。
	claudeFactsStartupAttempts = 12
	claudeFactsStartupBackoff  = 4 * time.Second
)

// 构建信息在首页内嵌的 <script id="signin-facts"> JSON 里。
var signinFactsPattern = regexp.MustCompile(`(?s)<script type="application/json" id="signin-facts">(.*?)</script>`)
var clientShaPattern = regexp.MustCompile(`"clientSha"\s*:\s*"([0-9a-f]{40})"`)
var clientVersionPattern = regexp.MustCompile(`"clientVersion"\s*:\s*"([^"]{1,32})"`)

// claudeBuild 是上游前端构建信息。
type claudeBuild struct {
	SHA     string
	Version string
}

var claudeBuildCache struct {
	sync.RWMutex
	build     claudeBuild
	fetchedAt time.Time
	err       error
}

// 抓取客户端在进程内复用。Cloudflare 放行后会下发 cf_clearance 一类 cookie，
// 复用同一个 client 才能保留它们；每次重建客户端会让成功率明显变差。
var (
	fetchClientMu sync.Mutex
	fetchClient   tlsclient.HttpClient
	fetchClientPr string
)

func buildHTTPClient(proxy string) (tlsclient.HttpClient, error) {
	fetchClientMu.Lock()
	defer fetchClientMu.Unlock()
	if fetchClient != nil && fetchClientPr == proxy {
		return fetchClient, nil
	}
	jar, _ := cookiejar.New(nil)
	client, err := tlsclient.NewHttpClient(tlsclient.NewNoopLogger(),
		tlsclient.WithClientProfile(profiles.Chrome_146),
		tlsclient.WithTimeoutSeconds(int(claudeFactsTimeout.Seconds())),
		tlsclient.WithCookieJar(jar),
		tlsclient.WithInsecureSkipVerify(),
	)
	if err != nil {
		return nil, err
	}
	if proxy != "" {
		_ = client.SetProxy(proxy)
	}
	fetchClient, fetchClientPr = client, proxy
	return client, nil
}

// fetchClaudeBuild 抓取首页并解析构建信息。
func fetchClaudeBuild(proxy string) (claudeBuild, error) {
	client, err := buildHTTPClient(proxy)
	if err != nil {
		return claudeBuild{}, fmt.Errorf("创建抓取客户端失败: %w", err)
	}
	req, err := fhttp.NewRequest(fhttp.MethodGet, claudeFactsURL, nil)
	if err != nil {
		return claudeBuild{}, fmt.Errorf("构造首页请求失败: %w", err)
	}
	// 补齐真实 Chrome 会发送的头部，缺少 sec-ch-ua 时更容易触发 Cloudflare 挑战。
	req.Header.Set("user-agent", claudeAIUserAgent)
	req.Header.Set("accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8")
	req.Header.Set("accept-language", claudeAcceptLanguage)
	req.Header.Set("sec-ch-ua", `"Chromium";v="149", "Google Chrome";v="149", "Not?A_Brand";v="24"`)
	req.Header.Set("sec-ch-ua-mobile", "?0")
	req.Header.Set("sec-ch-ua-platform", `"Windows"`)
	req.Header.Set("sec-fetch-dest", "document")
	req.Header.Set("sec-fetch-mode", "navigate")
	req.Header.Set("sec-fetch-site", "none")
	req.Header.Set("sec-fetch-user", "?1")
	req.Header.Set("upgrade-insecure-requests", "1")

	resp, err := client.Do(req)
	if err != nil {
		return claudeBuild{}, fmt.Errorf("请求首页失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return claudeBuild{}, fmt.Errorf("读取首页失败: %w", err)
	}
	if resp.StatusCode != fhttp.StatusOK {
		return claudeBuild{}, fmt.Errorf("首页 HTTP %d（可能被 Cloudflare 拦截）", resp.StatusCode)
	}

	block := signinFactsPattern.FindSubmatch(body)
	if block == nil {
		return claudeBuild{}, fmt.Errorf("首页未找到 signin-facts，页面结构可能已变化")
	}
	sha := clientShaPattern.FindSubmatch(block[1])
	if sha == nil {
		return claudeBuild{}, fmt.Errorf("signin-facts 中未找到 clientSha")
	}
	build := claudeBuild{SHA: string(sha[1]), Version: claudeClientVersion}
	if version := clientVersionPattern.FindSubmatch(block[1]); version != nil {
		build.Version = string(version[1])
	}
	return build, nil
}

// refreshClaudeBuild 抓取并更新缓存，失败时保留旧值。
func refreshClaudeBuild() (claudeBuild, error) {
	build, err := fetchClaudeBuild(config.Get().Proxy)

	claudeBuildCache.Lock()
	defer claudeBuildCache.Unlock()
	if err != nil {
		claudeBuildCache.err = err
		// 保留上一次成功的值；从未成功过时才回退到内置常量。
		if claudeBuildCache.build.SHA == "" {
			claudeBuildCache.build = claudeBuild{SHA: claudeClientSHA, Version: claudeClientVersion}
		}
		return claudeBuildCache.build, err
	}
	changed := claudeBuildCache.build.SHA != "" && claudeBuildCache.build.SHA != build.SHA
	claudeBuildCache.build = build
	claudeBuildCache.fetchedAt = time.Now()
	claudeBuildCache.err = nil
	if changed {
		slog.Info("[上游构建] client-sha 已更新", "sha", build.SHA, "version", build.Version)
	}
	return build, nil
}

// CurrentClaudeBuild 返回缓存的上游构建信息，未就绪时返回内置常量。
func CurrentClaudeBuild() claudeBuild {
	claudeBuildCache.RLock()
	defer claudeBuildCache.RUnlock()
	if claudeBuildCache.build.SHA == "" {
		return claudeBuild{SHA: claudeClientSHA, Version: claudeClientVersion}
	}
	return claudeBuildCache.build
}

// UpstreamBuildLabel 返回可展示的上游构建描述。
func UpstreamBuildLabel() string {
	build := CurrentClaudeBuild()
	if build.SHA == "" {
		return ""
	}
	if build.Version == "" {
		return build.SHA
	}
	return build.Version + " · " + build.SHA[:12]
}

// StartClaudeBuildMonitor 启动后台刷新。首次抓取会同步重试若干次，
// 因为 Cloudflare 对首页的挑战有概率性放行；之后按固定间隔刷新。
func StartClaudeBuildMonitor() {
	if os.Getenv("CLAUDE2API_DISABLE_BUILD_FETCH") != "" {
		slog.Info("[上游构建] 已通过环境变量禁用动态抓取，使用内置 client-sha")
		return
	}
	go func() {
		// 首次抓取：最多重试几次，避开 Cloudflare 的随机挑战。
		for attempt := 1; attempt <= claudeFactsStartupAttempts; attempt++ {
			if build, err := refreshClaudeBuild(); err == nil {
				slog.Info("[上游构建] 已获取 client-sha", "sha", build.SHA, "version", build.Version)
				break
			} else if attempt == claudeFactsStartupAttempts {
				slog.Warn("[上游构建] 首次抓取失败，暂用内置值", "err", err)
			} else {
				slog.Debug("[上游构建] 首次抓取失败，准备重试", "attempt", attempt, "err", err)
				time.Sleep(claudeFactsStartupBackoff)
			}
		}
		for {
			claudeBuildCache.RLock()
			ok := claudeBuildCache.err == nil && !claudeBuildCache.fetchedAt.IsZero()
			claudeBuildCache.RUnlock()
			interval := claudeFactsRefreshInterval
			if !ok {
				interval = claudeFactsRetryInterval
			}
			time.Sleep(interval)
			if _, err := refreshClaudeBuild(); err != nil {
				slog.Debug("[上游构建] 刷新失败，保留上次的值", "err", err)
			}
		}
	}()
}
