package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"

	"fourport/internal/client"
)

//go:embed all:frontend/dist
var assets embed.FS

type State struct {
	RelayAddr    string `json:"relay_addr"`
	Token        string `json:"token"`
	ServiceID    string `json:"service_id"`
	ServiceName  string `json:"service_name"`
	LocalHost    string `json:"local_host"`
	LocalPort    int    `json:"local_port"`
	Running      bool   `json:"running"`
	LastError    string `json:"last_error"`
	StartedAt    string `json:"started_at,omitempty"`
	ConfigPath   string `json:"config_path"`
	AccessReady  bool   `json:"access_ready"`
	LocalAddress string `json:"local_address"`
	NextStep     string `json:"next_step"`
}

type App struct {
	ctx context.Context

	mu         sync.Mutex
	configPath string
	state      State
	cancel     context.CancelFunc
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	app, err := NewApp("configs/client.gui.json")
	if err != nil {
		log.Fatal(err)
	}

	err = wails.Run(&options.App{
		Title:  "4Port Access Desktop",
		Width:  1080,
		Height: 820,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		Bind: []interface{}{
			app,
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}

func NewApp(configPath string) (*App, error) {
	if configPath == "" {
		configPath = "configs/client.gui.json"
	}
	state := State{
		LocalHost:    "127.0.0.1",
		ConfigPath:   configPath,
		LocalAddress: "127.0.0.1:自动分配",
	}
	if loaded, err := loadState(configPath); err == nil {
		state = loaded
		state.ConfigPath = configPath
		if state.LocalHost == "" {
			state.LocalHost = "127.0.0.1"
		}
	}
	app := &App{configPath: configPath, state: state}
	if err := os.MkdirAll(filepathDir(configPath), 0o755); err != nil {
		return nil, err
	}
	if err := app.saveState(); err != nil {
		return nil, err
	}
	return app, nil
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

func (a *App) shutdown(context.Context) {
	a.StopMapping()
}

func (a *App) GetState() State {
	return a.snapshot()
}

func (a *App) ApplyAccessURL(accessURL string) (State, error) {
	accessURL = strings.TrimSpace(accessURL)
	if accessURL == "" || !strings.HasPrefix(accessURL, "http") {
		return State{}, fmt.Errorf("请粘贴完整的访问串")
	}
	resp, err := http.Get(accessURL)
	if err != nil {
		return State{}, fmt.Errorf("%s", friendlyAccessError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return State{}, fmt.Errorf("访问串已失效或不可用，请回到控制台重新生成")
	}

	var access struct {
		RelayAddr   string    `json:"relay_addr"`
		Token       string    `json:"token"`
		ServiceID   string    `json:"service_id"`
		ServiceName string    `json:"service_name"`
		ExpiresAt   time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&access); err != nil {
		return State{}, fmt.Errorf("访问串内容无法识别，请重新复制完整链接")
	}

	a.mu.Lock()
	a.state.RelayAddr = access.RelayAddr
	a.state.Token = access.Token
	a.state.ServiceID = access.ServiceID
	a.state.ServiceName = access.ServiceName
	state := a.snapshotLocked()
	a.mu.Unlock()
	if err := a.saveState(); err != nil {
		return State{}, fmt.Errorf("保存访问配置失败，请检查配置目录是否可写")
	}
	return state, nil
}

func (a *App) SaveLocalPort(localPort string) (State, error) {
	port := 0
	var err error
	if strings.TrimSpace(localPort) != "" {
		port, err = strconv.Atoi(strings.TrimSpace(localPort))
		if err != nil || port <= 0 {
			return State{}, fmt.Errorf("本地端口必须是大于 0 的数字")
		}
	}

	a.mu.Lock()
	a.state.LocalPort = port
	state := a.snapshotLocked()
	a.mu.Unlock()
	if err := a.saveState(); err != nil {
		return State{}, fmt.Errorf("保存本地端口失败，请稍后重试")
	}
	return state, nil
}

func (a *App) StartMapping() (State, error) {
	a.mu.Lock()
	if a.state.Running {
		state := a.snapshotLocked()
		a.mu.Unlock()
		return state, nil
	}
	if strings.TrimSpace(a.state.RelayAddr) == "" || strings.TrimSpace(a.state.Token) == "" {
		a.mu.Unlock()
		return State{}, fmt.Errorf("请先粘贴访问串")
	}

	port := a.state.LocalPort
	host := nonEmpty(a.state.LocalHost, "127.0.0.1")
	if port > 0 {
		if err := ensurePortAvailable(host, port); err != nil {
			a.mu.Unlock()
			return State{}, fmt.Errorf("%s", friendlyAccessError(err))
		}
	}
	if port == 0 {
		var err error
		port, err = pickFreePort(host)
		if err != nil {
			a.mu.Unlock()
			return State{}, fmt.Errorf("%s", friendlyAccessError(err))
		}
		a.state.LocalPort = port
	}

	cfg := client.Config{
		RelayAddr:        a.state.RelayAddr,
		Token:            a.state.Token,
		LocalHost:        host,
		LocalPort:        port,
		HeartbeatSeconds: 15,
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.state.Running = true
	a.state.LastError = ""
	a.state.StartedAt = time.Now().Format("2006-01-02 15:04:05")
	state := a.snapshotLocked()
	a.mu.Unlock()
	if err := a.saveState(); err != nil {
		return State{}, fmt.Errorf("保存映射状态失败，请稍后重试")
	}

	go func(runCfg client.Config) {
		err := client.Run(ctx, runCfg)
		a.mu.Lock()
		defer a.mu.Unlock()
		if err != nil && !errors.Is(err, context.Canceled) {
			a.state.LastError = friendlyAccessError(err)
		}
		a.state.Running = false
		a.cancel = nil
	}(cfg)

	return state, nil
}

func (a *App) StopMapping() State {
	a.mu.Lock()
	cancel := a.cancel
	a.cancel = nil
	a.state.Running = false
	state := a.snapshotLocked()
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return state
}

func (a *App) snapshot() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.snapshotLocked()
}

func (a *App) snapshotLocked() State {
	state := a.state
	state.AccessReady = strings.TrimSpace(state.RelayAddr) != "" &&
		strings.TrimSpace(state.Token) != "" &&
		strings.TrimSpace(state.ServiceID) != ""
	if host := nonEmpty(state.LocalHost, "127.0.0.1"); state.LocalPort > 0 {
		state.LocalAddress = host + ":" + strconv.Itoa(state.LocalPort)
	} else {
		state.LocalAddress = host + ":自动分配"
	}
	switch {
	case !state.AccessReady:
		state.NextStep = "先粘贴控制台里的访问串"
	case !state.Running:
		state.NextStep = "点击启动映射，生成本地可连接地址"
	default:
		state.NextStep = "直接在你的应用里连接 " + state.LocalAddress
	}
	return state
}

func (a *App) saveState() error {
	a.mu.Lock()
	state := a.snapshotLocked()
	a.mu.Unlock()
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(a.configPath, data, 0o644)
}

func loadState(path string) (State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return State{}, err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return State{}, err
	}
	return state, nil
}

func pickFreePort(host string) (int, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(nonEmpty(host, "127.0.0.1"), "0"))
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("unexpected local addr type")
	}
	return addr.Port, nil
}

func ensurePortAvailable(host string, port int) error {
	ln, err := net.Listen("tcp", net.JoinHostPort(nonEmpty(host, "127.0.0.1"), strconv.Itoa(port)))
	if err != nil {
		return err
	}
	return ln.Close()
}

func filepathDir(path string) string {
	lastSlash := strings.LastIndex(path, "/")
	if lastSlash < 0 {
		return "."
	}
	if lastSlash == 0 {
		return "/"
	}
	return path[:lastSlash]
}

func nonEmpty(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func friendlyAccessError(err error) string {
	if err == nil {
		return ""
	}
	message := strings.TrimSpace(err.Error())
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "address already in use"):
		return "这个本地端口已经被其他程序占用，请换一个端口或使用自动分配"
	case strings.Contains(lower, "connection refused"):
		return "连接失败，请确认中转服务可访问，或目标服务已经启动"
	case strings.Contains(lower, "no such host"):
		return "找不到目标地址，请检查网络或稍后重试"
	case strings.Contains(lower, "i/o timeout"), strings.Contains(lower, "timeout"):
		return "连接超时，请确认当前网络可以访问目标地址"
	case strings.Contains(lower, "access_url"), strings.Contains(lower, "local_port"):
		return "请检查当前填写内容是否完整"
	case strings.Contains(lower, "unexpected local addr type"):
		return "本地地址分配失败，请换一个端口后重试"
	default:
		return message
	}
}
