// Package config 管理运行时配置。
//
// 配置不再来自 YAML 文件：全部配置项保存在 SQLite 的 settings 表里，
// 由管理后台读写。每个字段都声明是否需要重启才能生效，后台据此提示用户。
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Settings 是运行时配置。
type Settings struct {
	Proxy                      string `json:"proxy"`
	WebHost                    string `json:"web_host"`
	WebPort                    int    `json:"web_port"`
	WebUCHost                  string `json:"web_uc_host"`
	AdminPassword              string `json:"-"`
	StatusCheckIntervalSeconds int    `json:"status_check_interval_seconds"`
	RetryCount                 int    `json:"retry_count"`
	ChatDelete                 bool   `json:"chat_delete"`
	MaxChatHistoryLength       int    `json:"max_chat_history_length"`
	RemoveInvalidAccount       bool   `json:"remove_invalid_account"`
	DetailedAPILog             bool   `json:"detailed_api_log"`
	ImportConcurrency          int    `json:"import_concurrency"`
}

// Field 描述一个可在后台编辑的配置项。
type Field struct {
	Key     string `json:"key"`
	Restart bool   `json:"restart"` // 修改后必须重启进程才能生效
	Secret  bool   `json:"secret"`  // 读取时不回显原值
}

// Fields 是全部配置项，顺序与后台展示顺序无关。
var Fields = []Field{
	// 监听地址与端口改动需要重启：热切换会掐断正在进行的流式对话。
	{Key: "web_host", Restart: true},
	{Key: "web_port", Restart: true},
	{Key: "web_uc_host"},
	{Key: "admin_password", Secret: true},
	{Key: "proxy"},
	{Key: "retry_count"},
	{Key: "max_chat_history_length"},
	{Key: "chat_delete"},
	{Key: "status_check_interval_seconds"},
	{Key: "remove_invalid_account"},
	{Key: "detailed_api_log"},
	{Key: "import_concurrency"},
}

// DefaultAdminPassword 是首次启动时使用的管理密码。
const DefaultAdminPassword = "claude2api"

const (
	minStatusInterval = 60
	maxRetryCount     = 8
	minHistoryLength  = 1000
	maxImportWorkers  = 50
)

// Store 持久化配置的存储层，由 repository 实现。
type Store interface {
	LoadSettings() (string, error)
	SaveSettings(string) error
}

var (
	baseDir string
	store   Store

	current   Settings
	currentMu sync.RWMutex

	watchers   = map[chan struct{}]struct{}{}
	watchersMu sync.Mutex
)

// Load 解析工作目录并读取配置文件；文件不存在时使用内置默认值。
func Load() {
	baseDir = resolveBaseDir()
	store = fileStore{}
	Reload()
}

// resolveBaseDir 选择启动目录：配置文件和 data/ 都放在这里。
func resolveBaseDir() string {
	if dir := strings.TrimSpace(os.Getenv("CLAUDE2API_HOME")); dir != "" {
		return dir
	}
	// 从源码目录运行时，配置留在项目内，方便开发调试。
	if wd, err := os.Getwd(); err == nil {
		if _, err := os.Stat(filepath.Join(wd, "go.mod")); err == nil {
			return wd
		}
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe)
	}
	wd, _ := os.Getwd()
	return wd
}

// BaseDir 返回启动目录。
func BaseDir() string { return baseDir }

// Path 返回配置文件的绝对路径。
func Path() string { return filepath.Join(baseDir, "config.json") }

// fileStore 把配置读写到启动目录下的 config.json。
type fileStore struct{}

func (fileStore) LoadSettings() (string, error) {
	data, err := os.ReadFile(Path())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return string(data), nil
}

// SaveSettings 原子写入：先写临时文件再改名，避免断电留下半个文件。
func (fileStore) SaveSettings(value string) error {
	path := Path()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(value), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func defaults() Settings {
	return Settings{
		WebHost:                    "0.0.0.0",
		WebPort:                    8787,
		// 留空表示按主域名自动派生（127.0.0.1 → localhost，其余 → uc.<主域名>），
		// 用户不需要理解这个值。
		WebUCHost:                  "",
		AdminPassword:              DefaultAdminPassword,
		StatusCheckIntervalSeconds: 21600,
		ChatDelete:                 true,
		MaxChatHistoryLength:       12000,
		ImportConcurrency:          10,
	}
}

// BindStore 绑定持久化存储，仅测试需要覆盖。
func BindStore(s Store) { store = s }

// Reload 从存储读取配置，缺失项保留默认值。
func Reload() {
	s := defaults()
	if store != nil {
		if raw, err := store.LoadSettings(); err != nil {
			slog.Warn("[配置] 读取配置失败，使用默认值", "err", err)
		} else if strings.TrimSpace(raw) != "" {
			if err := json.Unmarshal([]byte(raw), &s); err != nil {
				slog.Warn("[配置] 配置内容损坏，使用默认值", "err", err)
				s = defaults()
			}
		}
	}
	currentMu.Lock()
	current = normalize(s)
	currentMu.Unlock()
}

// Get 返回当前配置快照。
func Get() Settings {
	currentMu.RLock()
	defer currentMu.RUnlock()
	return current
}

// normalize 修正空值和越界值，避免坏配置让服务无法启动。
func normalize(s Settings) Settings {
	s.Proxy = strings.TrimSpace(s.Proxy)
	s.AdminPassword = strings.TrimSpace(s.AdminPassword)
	s.WebHost = strings.TrimSpace(s.WebHost)
	s.WebUCHost = strings.TrimSpace(s.WebUCHost)
	if s.WebHost == "" {
		s.WebHost = "0.0.0.0"
	}
	// web_uc_host 允许为空：空表示按主域名自动派生。
	if s.AdminPassword == "" {
		s.AdminPassword = DefaultAdminPassword
	}
	if s.WebPort <= 0 || s.WebPort > 65535 {
		s.WebPort = 8787
	}
	if s.StatusCheckIntervalSeconds < minStatusInterval {
		s.StatusCheckIntervalSeconds = minStatusInterval
	}
	if s.RetryCount < 0 {
		s.RetryCount = 0
	}
	if s.RetryCount > maxRetryCount {
		s.RetryCount = maxRetryCount
	}
	if s.MaxChatHistoryLength < minHistoryLength {
		s.MaxChatHistoryLength = minHistoryLength
	}
	if s.ImportConcurrency <= 0 {
		s.ImportConcurrency = 10
	}
	if s.ImportConcurrency > maxImportWorkers {
		s.ImportConcurrency = maxImportWorkers
	}
	return s
}

// UpdateResult 描述一次配置保存的结果。
type UpdateResult struct {
	Settings Settings `json:"settings"`
	Changed  []string `json:"changed"`
	Restart  []string `json:"restart"` // 本次修改中需要重启才生效的项
	Rejected []string `json:"rejected"`
}

// Update 应用一批配置修改并持久化。返回哪些项已立即生效、哪些需要重启。
func Update(patch map[string]any) (UpdateResult, error) {
	currentMu.Lock()
	next := current
	changed := make([]string, 0, len(patch))
	rejected := make([]string, 0)

	apply := func(key string, fn func() bool) {
		if _, ok := patch[key]; !ok {
			return
		}
		if fn() {
			changed = append(changed, key)
		} else {
			rejected = append(rejected, key)
		}
	}

	apply("web_host", func() bool {
		v := strings.TrimSpace(fmt.Sprint(patch["web_host"]))
		if v == "" {
			return false
		}
		next.WebHost = v
		return true
	})
	apply("web_port", func() bool {
		port, ok := toInt(patch["web_port"])
		if !ok || port <= 0 || port > 65535 {
			return false
		}
		next.WebPort = port
		return true
	})
	apply("web_uc_host", func() bool {
		// 空值合法：表示自动派生。
		next.WebUCHost = strings.TrimSpace(fmt.Sprint(patch["web_uc_host"]))
		return true
	})
	apply("admin_password", func() bool {
		// 空字符串表示「不修改」，避免前端回显时把密码清空。
		v := strings.TrimSpace(fmt.Sprint(patch["admin_password"]))
		if v == "" {
			return false
		}
		next.AdminPassword = v
		return true
	})
	apply("proxy", func() bool {
		v := strings.TrimSpace(fmt.Sprint(patch["proxy"]))
		if v != "" && !strings.Contains(v, "://") {
			return false
		}
		next.Proxy = v
		return true
	})
	apply("retry_count", func() bool {
		n, ok := toInt(patch["retry_count"])
		if !ok || n < 0 || n > maxRetryCount {
			return false
		}
		next.RetryCount = n
		return true
	})
	apply("max_chat_history_length", func() bool {
		n, ok := toInt(patch["max_chat_history_length"])
		if !ok || n < minHistoryLength {
			return false
		}
		next.MaxChatHistoryLength = n
		return true
	})
	apply("chat_delete", func() bool {
		b, ok := toBool(patch["chat_delete"])
		if !ok {
			return false
		}
		next.ChatDelete = b
		return true
	})
	apply("status_check_interval_seconds", func() bool {
		n, ok := toInt(patch["status_check_interval_seconds"])
		if !ok || n < minStatusInterval {
			return false
		}
		next.StatusCheckIntervalSeconds = n
		return true
	})
	apply("remove_invalid_account", func() bool {
		b, ok := toBool(patch["remove_invalid_account"])
		if !ok {
			return false
		}
		next.RemoveInvalidAccount = b
		return true
	})
	apply("detailed_api_log", func() bool {
		b, ok := toBool(patch["detailed_api_log"])
		if !ok {
			return false
		}
		next.DetailedAPILog = b
		return true
	})
	apply("import_concurrency", func() bool {
		n, ok := toInt(patch["import_concurrency"])
		if !ok || n <= 0 || n > maxImportWorkers {
			return false
		}
		next.ImportConcurrency = n
		return true
	})

	if len(changed) == 0 {
		currentMu.Unlock()
		if len(rejected) > 0 {
			return UpdateResult{}, fmt.Errorf("配置值不合法：%s", strings.Join(rejected, ", "))
		}
		return UpdateResult{Settings: current, Changed: []string{}, Restart: []string{}, Rejected: []string{}}, nil
	}

	next = normalize(next)
	current = next
	currentMu.Unlock()

	restart := make([]string, 0)
	for _, key := range changed {
		if f, ok := fieldByKey(key); ok && f.Restart {
			restart = append(restart, key)
		}
	}
	if err := persist(next); err != nil {
		return UpdateResult{Settings: next, Changed: changed, Restart: restart, Rejected: rejected}, err
	}
	notify()
	return UpdateResult{Settings: next, Changed: changed, Restart: restart, Rejected: rejected}, nil
}

func persist(s Settings) error {
	if store == nil {
		return errors.New("配置存储未初始化")
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return store.SaveSettings(string(data))
}

func fieldByKey(key string) (Field, bool) {
	for _, f := range Fields {
		if f.Key == key {
			return f, true
		}
	}
	return Field{}, false
}

// Watch 注册配置变更通知，返回只读信号通道。
func Watch() <-chan struct{} {
	ch := make(chan struct{}, 1)
	watchersMu.Lock()
	watchers[ch] = struct{}{}
	watchersMu.Unlock()
	return ch
}

func notify() {
	watchersMu.Lock()
	defer watchersMu.Unlock()
	for ch := range watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// PasswordIsDefault 表示管理密码仍是内置默认值。
func PasswordIsDefault() bool {
	return Get().AdminPassword == DefaultAdminPassword
}

// DataDir 返回数据目录。
func DataDir() string {
	return filepath.Join(baseDir, "data")
}

// DBPath 返回数据库路径。
func DBPath() string {
	return filepath.Join(DataDir(), "app.db")
}

func toInt(v any) (int, bool) {
	switch value := v.(type) {
	case float64:
		return int(value), true
	case int:
		return value, true
	case string:
		text := strings.TrimSpace(value)
		if text == "" {
			return 0, false
		}
		var n int
		if _, err := fmt.Sscan(text, &n); err != nil {
			return 0, false
		}
		return n, true
	}
	return 0, false
}

func toBool(v any) (bool, bool) {
	switch value := v.(type) {
	case bool:
		return value, true
	case string:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", "1", "yes", "on":
			return true, true
		case "false", "0", "no", "off":
			return false, true
		}
	}
	return false, false
}
