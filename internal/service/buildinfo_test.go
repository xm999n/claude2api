package service

import (
	"testing"
	"time"
)

// 首页里 signin-facts 的真实形状（截取开头部分），用于验证解析规则。
const sampleSigninFactsPage = `<!doctype html><html><head>
<script type="application/json" id="signin-facts">{"env":"production","clientSha":"83d54466967a6a6ba0b36f0ce64e72f2fe1c9635","clientVersion":"1.0.0","clientBuild":"1796757015","googleClientId":"1062961139910-x.apps.googleusercontent.com","appBootFiles":["https://assets-proxy.anthropic.com/claude-ai/v2/abc.js"]}</script>
</head><body></body></html>`

func TestParseSigninFacts(t *testing.T) {
	block := signinFactsPattern.FindSubmatch([]byte(sampleSigninFactsPage))
	if block == nil {
		t.Fatal("signin-facts 未匹配")
	}
	sha := clientShaPattern.FindSubmatch(block[1])
	if sha == nil {
		t.Fatal("clientSha 未匹配")
	}
	if got, want := string(sha[1]), "83d54466967a6a6ba0b36f0ce64e72f2fe1c9635"; got != want {
		t.Errorf("clientSha = %q, want %q", got, want)
	}
	version := clientVersionPattern.FindSubmatch(block[1])
	if version == nil {
		t.Fatal("clientVersion 未匹配")
	}
	if got, want := string(version[1]), "1.0.0"; got != want {
		t.Errorf("clientVersion = %q, want %q", got, want)
	}
}

func TestParseSigninFactsMissingBlock(t *testing.T) {
	if block := signinFactsPattern.FindSubmatch([]byte("<html>Just a moment...</html>")); block != nil {
		t.Fatal("Cloudflare 挑战页不应匹配到 signin-facts")
	}
}

func TestParseSigninFactsRejectsBadSHA(t *testing.T) {
	page := `<script type="application/json" id="signin-facts">{"clientSha":"not-a-sha","clientVersion":"1.0.0"}</script>`
	block := signinFactsPattern.FindSubmatch([]byte(page))
	if block == nil {
		t.Fatal("signin-facts 未匹配")
	}
	if sha := clientShaPattern.FindSubmatch(block[1]); sha != nil {
		t.Errorf("非 40 位十六进制不应匹配，得到 %q", sha[1])
	}
}

// 抓取失败时必须保留上一次成功的值，而不是退回内置常量。
func TestBuildCacheKeepsLastGoodValue(t *testing.T) {
	original := claudeBuildCache.build
	t.Cleanup(func() { claudeBuildCache.build = original })

	claudeBuildCache.build = claudeBuild{SHA: "aaaa", Version: "1.0.0"}
	claudeBuildCache.err = nil
	claudeBuildCache.fetchedAt = time.Now()

	claudeBuildCache.Lock()
	claudeBuildCache.err = errForTest
	claudeBuildCache.Unlock()

	if got := CurrentClaudeBuild(); got.SHA != "aaaa" {
		t.Errorf("失败后 SHA = %q, want %q（应保留上次成功的值）", got.SHA, "aaaa")
	}
}

// 从未成功抓取过时，回退到内置常量，保证请求头不为空。
func TestBuildCacheFallsBackWhenEmpty(t *testing.T) {
	original := claudeBuildCache.build
	t.Cleanup(func() { claudeBuildCache.build = original })

	claudeBuildCache.build = claudeBuild{}
	if got := CurrentClaudeBuild(); got.SHA != claudeClientSHA || got.Version != claudeClientVersion {
		t.Errorf("空缓存应回退到内置值，得到 %+v", got)
	}
}

// BuildHeaders 必须使用缓存中的构建信息，而不是常量。
func TestBuildHeadersUsesCurrentBuild(t *testing.T) {
	original := claudeBuildCache.build
	t.Cleanup(func() { claudeBuildCache.build = original })

	claudeBuildCache.build = claudeBuild{SHA: "bbbb", Version: "9.9.9"}
	headers := BuildHeaders("seed@example.com")
	if got := headers["anthropic-client-sha"]; got != "bbbb" {
		t.Errorf("anthropic-client-sha = %q, want %q", got, "bbbb")
	}
	if got := headers["anthropic-client-version"]; got != "9.9.9" {
		t.Errorf("anthropic-client-version = %q, want %q", got, "9.9.9")
	}
	if got := headers["anthropic-client-platform"]; got != "web_claude_ai" {
		t.Errorf("anthropic-client-platform = %q, want web_claude_ai", got)
	}
}

var errForTest = &testError{"simulated fetch failure"}

type testError struct{ msg string }

func (e *testError) Error() string { return e.msg }
