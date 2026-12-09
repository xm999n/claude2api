package router

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"claude2api/internal/adapter"
	"claude2api/internal/config"
	"claude2api/internal/handler"
	"claude2api/internal/middleware"
	"claude2api/web"

	"github.com/gin-gonic/gin"
)

// NewMainEngine 构造主站引擎。
func NewMainEngine() *gin.Engine {
	r := gin.Default()
	r.GET("/api/version", handler.AppVersion)
	r.GET("/api/changelog", handler.AppChangelog)

	admin := r.Group("/api")
	admin.Use(middleware.AdminAuth())
	admin.POST("/login", handler.AdminLogin)
	admin.POST("/logout", handler.AdminLogout)

	admin.GET("/accounts", handler.AdminAccounts)
	admin.POST("/accounts/import", handler.AdminImportAccounts)
	admin.POST("/accounts/refresh", handler.AdminRefreshAccount)
	admin.GET("/config", handler.AdminGetConfig)
	admin.POST("/config", handler.AdminUpdateConfig)
	admin.POST("/delete", handler.AdminDeleteAccount)
	admin.POST("/delete-expired", handler.AdminDeleteExpired)

	admin.GET("/keys", handler.AdminListKeys)
	admin.POST("/keys", handler.AdminCreateKey)
	admin.POST("/keys/update", handler.AdminUpdateKey)
	admin.POST("/keys/delete", handler.AdminDeleteKey)

	admin.GET("/logs", handler.AdminListLogs)
	admin.GET("/usage", handler.AdminUsage)
	admin.GET("/logs/:id", handler.AdminGetLog)
	admin.POST("/logs/delete", handler.AdminDeleteLogs)

	pool := r.Group("/pool")
	pool.Use(middleware.PoolAuth())
	pool.GET("/api/list", handler.PoolList)
	pool.GET("/api/select", handler.PoolSelect)

	// 2api 必须早于 NoRoute 反代。
	api := r.Group("/v1")
	api.Use(middleware.APIKey())
	api.Use(func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, adapter.MaxAPIBodyBytes)
		c.Next()
	})
	api.GET("/models", adapter.ListModels)
	api.POST("/chat/completions", adapter.OpenAIChat)
	api.POST("/responses", adapter.OpenAIResponses)
	api.POST("/messages", adapter.AnthropicMessages)

	r.StaticFS("/static", http.FS(web.FS))
	r.GET("/", page("index.html"))

	r.NoRoute(handler.ServeMainProxy)
	return r
}

func newSinglePortHandler() http.Handler {
	mainEngine := NewMainEngine()
	ucEngine := gin.Default()
	ucEngine.NoRoute(handler.ServeUCProxy)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if handler.IsUCHost(r.Host) {
			ucEngine.ServeHTTP(w, r)
			return
		}
		mainEngine.ServeHTTP(w, r)
	})
}

func page(name string) gin.HandlerFunc {
	data, err := web.FS.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return func(c *gin.Context) { c.Data(http.StatusOK, "text/html; charset=utf-8", data) }
}

// RunServer 启动 Web 服务。
//
// 监听地址与端口改动需要重启进程：热切换会掐断正在进行的流式对话，
// 而且绑定失败时无法同步告知用户，所以后台只提示重启。
func RunServer() {
	s := config.Get()
	gin.SetMode(gin.ReleaseMode)

	addr := listenAddr(s)
	printBanner(addr)
	server := http.Server{Addr: addr, Handler: newSinglePortHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("[web] 主站启动失败", "err", err)
	}
}

func listenAddr(s config.Settings) string {
	return net.JoinHostPort(s.WebHost, strconv.Itoa(s.WebPort))
}

func printBanner(addr string) {
	fmt.Printf("启动在: http://%s\n", addr)
	fmt.Println("[web] 按 Ctrl+C 停止")
}
