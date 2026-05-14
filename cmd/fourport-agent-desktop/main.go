package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"

	"fourport/internal/agent"
	"fourport/internal/protocol"
)

//go:embed all:frontend/dist
var assets embed.FS

type State struct {
	Config       agent.Config `json:"config"`
	Running      bool         `json:"running"`
	LastError    string       `json:"last_error"`
	StartedAt    string       `json:"started_at,omitempty"`
	ConfigPath   string       `json:"config_path"`
	BindReady    bool         `json:"bind_ready"`
	ServiceCount int          `json:"service_count"`
	NextStep     string       `json:"next_step"`
}

type App struct {
	ctx context.Context

	mu         sync.Mutex
	configPath string
	agentCfg   agent.Config
	running    bool
	lastError  string
	startedAt  time.Time
	cancel     context.CancelFunc
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	app, err := NewApp("configs/agent.gui.json")
	if err != nil {
		log.Fatal(err)
	}

	err = wails.Run(&options.App{
		Title:  "4Port Agent Desktop",
		Width:  1120,
		Height: 860,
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
		configPath = "configs/agent.gui.json"
	}
	cfg := agent.DefaultConfig()
	if loaded, err := agent.LoadConfig(configPath); err == nil {
		cfg = loaded
	}
	app := &App{
		configPath: configPath,
		agentCfg:   cfg,
	}
	if err := os.MkdirAll(filepathDir(configPath), 0o755); err != nil {
		return nil, err
	}
	if err := agent.SaveConfig(configPath, cfg); err != nil {
		return nil, err
	}
	return app, nil
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

func (a *App) shutdown(context.Context) {
	a.StopAgent()
}

func (a *App) GetState() State {
	return a.snapshot()
}

func (a *App) ApplyBindURL(bindURL string) (State, error) {
	bindURL = strings.TrimSpace(bindURL)
	if bindURL == "" || !strings.HasPrefix(bindURL, "http") {
		return State{}, fmt.Errorf("请粘贴完整的绑定串")
	}
	resp, err := http.Get(bindURL)
	if err != nil {
		return State{}, fmt.Errorf("%s", friendlyAgentError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return State{}, fmt.Errorf("绑定串已失效或不可用，请回到控制台重新生成")
	}

	var bind struct {
		RelayAddr   string    `json:"relay_addr"`
		AgentSecret string    `json:"agent_secret"`
		ExpiresAt   time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&bind); err != nil {
		return State{}, fmt.Errorf("绑定串内容无法识别，请重新复制完整链接")
	}

	a.mu.Lock()
	a.agentCfg.RelayAddr = bind.RelayAddr
	a.agentCfg.AgentSecret = bind.AgentSecret
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		return State{}, fmt.Errorf("保存本地配置失败，请检查配置目录是否可写")
	}
	return a.snapshot(), nil
}

func (a *App) SaveAgentID(agentID string) (State, error) {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return State{}, fmt.Errorf("请先填写设备名称")
	}
	a.mu.Lock()
	a.agentCfg.AgentID = agentID
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		return State{}, fmt.Errorf("保存设备名称失败，请稍后重试")
	}
	return a.snapshot(), nil
}

func (a *App) SaveService(serviceID, name, localHost, localPort string) (State, error) {
	serviceID = strings.TrimSpace(serviceID)
	if serviceID == "" {
		return State{}, fmt.Errorf("请先填写服务 ID")
	}
	port, err := strconv.Atoi(strings.TrimSpace(localPort))
	if err != nil || port <= 0 {
		return State{}, fmt.Errorf("本地端口必须是大于 0 的数字")
	}

	service := protocol.Service{
		ServiceID: serviceID,
		Name:      strings.TrimSpace(name),
		LocalHost: nonEmpty(strings.TrimSpace(localHost), "127.0.0.1"),
		LocalPort: port,
		Enabled:   true,
	}

	a.mu.Lock()
	replaced := false
	for i := range a.agentCfg.Services {
		if a.agentCfg.Services[i].ServiceID == service.ServiceID {
			a.agentCfg.Services[i] = service
			replaced = true
			break
		}
	}
	if !replaced {
		a.agentCfg.Services = append(a.agentCfg.Services, service)
	}
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		return State{}, fmt.Errorf("保存本地服务失败，请稍后重试")
	}
	return a.snapshot(), nil
}

func (a *App) DeleteService(serviceID string) (State, error) {
	serviceID = strings.TrimSpace(serviceID)
	a.mu.Lock()
	services := a.agentCfg.Services[:0]
	for _, service := range a.agentCfg.Services {
		if service.ServiceID != serviceID {
			services = append(services, service)
		}
	}
	a.agentCfg.Services = services
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		return State{}, fmt.Errorf("删除本地服务失败，请稍后重试")
	}
	return a.snapshot(), nil
}

func (a *App) StartAgent() (State, error) {
	a.mu.Lock()
	if a.running {
		state := a.snapshotLocked()
		a.mu.Unlock()
		return state, nil
	}
	cfg := a.agentCfg
	if strings.TrimSpace(cfg.AgentSecret) == "" || strings.TrimSpace(cfg.RelayAddr) == "" {
		a.mu.Unlock()
		return State{}, fmt.Errorf("请先绑定中转服务")
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.running = true
	a.lastError = ""
	a.startedAt = time.Now()
	state := a.snapshotLocked()
	a.mu.Unlock()

	go func(runCfg agent.Config) {
		err := agent.Run(ctx, runCfg)
		a.mu.Lock()
		defer a.mu.Unlock()
		if err != nil && !errors.Is(err, context.Canceled) {
			a.lastError = friendlyAgentError(err)
		}
		a.running = false
		a.cancel = nil
	}(cfg)

	return state, nil
}

func (a *App) StopAgent() State {
	a.mu.Lock()
	cancel := a.cancel
	a.cancel = nil
	a.running = false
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
	bindReady := strings.TrimSpace(a.agentCfg.AgentSecret) != "" && strings.TrimSpace(a.agentCfg.RelayAddr) != ""
	serviceCount := len(a.agentCfg.Services)
	state := State{
		Config:       a.agentCfg,
		Running:      a.running,
		LastError:    a.lastError,
		ConfigPath:   a.configPath,
		BindReady:    bindReady,
		ServiceCount: serviceCount,
	}
	if !a.startedAt.IsZero() {
		state.StartedAt = a.startedAt.Format("2006-01-02 15:04:05")
	}
	switch {
	case !bindReady:
		state.NextStep = "先粘贴控制台里的绑定串"
	case strings.TrimSpace(a.agentCfg.AgentID) == "":
		state.NextStep = "给当前设备起一个更容易识别的名称"
	case serviceCount == 0:
		state.NextStep = "至少添加一个要暴露的本地服务"
	case !a.running:
		state.NextStep = "点击启动，让当前设备接入中转服务"
	default:
		state.NextStep = "Agent 已运行，可以回到控制台生成访问串"
	}
	return state
}

func (a *App) saveConfig() error {
	a.mu.Lock()
	cfg := a.agentCfg
	a.mu.Unlock()
	return agent.SaveConfig(a.configPath, cfg)
}

func nonEmpty(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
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

func friendlyAgentError(err error) string {
	if err == nil {
		return ""
	}
	message := strings.TrimSpace(err.Error())
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "connection refused"):
		return "连接失败，请确认中转服务或本地服务已经启动"
	case strings.Contains(lower, "no such host"):
		return "找不到目标地址，请检查网络或稍后重试"
	case strings.Contains(lower, "i/o timeout"), strings.Contains(lower, "timeout"):
		return "连接超时，请确认当前网络可以访问目标地址"
	case strings.Contains(lower, "bind_url"), strings.Contains(lower, "agent_id"), strings.Contains(lower, "service_id"), strings.Contains(lower, "local_port"):
		return "请检查当前填写内容是否完整"
	default:
		return message
	}
}
