package agentgui

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"fourport/internal/agent"
	"fourport/internal/protocol"
)

type Config struct {
	ListenAddr  string
	ConfigPath  string
	OpenBrowser bool
}

type Server struct {
	cfg Config

	mu        sync.Mutex
	agentCfg  agent.Config
	running   bool
	lastError string
	startedAt time.Time
	cancel    context.CancelFunc
	tmpl      *template.Template
}

type pageData struct {
	State uiState
}

type uiState struct {
	Config       agent.Config `json:"config"`
	Running      bool         `json:"running"`
	LastError    string       `json:"last_error"`
	StartedAt    string       `json:"started_at,omitempty"`
	ConfigPath   string       `json:"config_path"`
	BindReady    bool         `json:"bind_ready"`
	ServiceCount int          `json:"service_count"`
	NextStep     string       `json:"next_step"`
}

type bindRequest struct {
	BindURL string `json:"bind_url"`
}

type addServiceRequest struct {
	ServiceID string `json:"service_id"`
	Name      string `json:"name"`
	LocalHost string `json:"local_host"`
	LocalPort string `json:"local_port"`
}

type bindResponse struct {
	Account     string    `json:"account"`
	RelayAddr   string    `json:"relay_addr"`
	AgentSecret string    `json:"agent_secret"`
	ExpiresAt   time.Time `json:"expires_at"`
}

func NewServer(cfg Config) (*Server, error) {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1:18090"
	}
	if cfg.ConfigPath == "" {
		cfg.ConfigPath = "configs/agent.gui.json"
	}

	agentCfg := agent.DefaultConfig()
	if loaded, err := agent.LoadConfig(cfg.ConfigPath); err == nil {
		agentCfg = loaded
	}

	tmpl, err := template.New("gui").Parse(guiHTML)
	if err != nil {
		return nil, err
	}

	return &Server{
		cfg:      cfg,
		agentCfg: agentCfg,
		tmpl:     tmpl,
	}, nil
}

func (s *Server) ListenAndServe() error {
	if err := os.MkdirAll(filepathDir(s.cfg.ConfigPath), 0o755); err != nil {
		return err
	}
	if err := agent.SaveConfig(s.cfg.ConfigPath, s.agentCfg); err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/bind", s.handleBind)
	mux.HandleFunc("/api/agent-id", s.handleAgentID)
	mux.HandleFunc("/api/service/add", s.handleAddService)
	mux.HandleFunc("/api/service/delete", s.handleDeleteService)
	mux.HandleFunc("/api/start", s.handleStart)
	mux.HandleFunc("/api/stop", s.handleStop)

	if s.cfg.OpenBrowser {
		go func() {
			time.Sleep(300 * time.Millisecond)
			_ = openBrowser("http://" + s.cfg.ListenAddr + "/")
		}()
	}

	server := &http.Server{
		Addr:              s.cfg.ListenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	return server.ListenAndServe()
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	data := pageData{State: s.snapshot()}
	if err := s.tmpl.Execute(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) handleBind(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req bindRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	bindURL := strings.TrimSpace(req.BindURL)
	if bindURL == "" || !strings.HasPrefix(bindURL, "http") {
		http.Error(w, "bind_url is required and must start with http", http.StatusBadRequest)
		return
	}

	resp, err := http.Get(bindURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		http.Error(w, "failed to consume bind url", http.StatusBadGateway)
		return
	}

	var bind bindResponse
	if err := json.NewDecoder(resp.Body).Decode(&bind); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	s.mu.Lock()
	s.agentCfg.RelayAddr = bind.RelayAddr
	s.agentCfg.AgentSecret = bind.AgentSecret
	s.mu.Unlock()

	if err := s.saveConfig(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) handleAgentID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var payload struct {
		AgentID string `json:"agent_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(payload.AgentID) == "" {
		http.Error(w, "agent_id is required", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	s.agentCfg.AgentID = strings.TrimSpace(payload.AgentID)
	s.mu.Unlock()

	if err := s.saveConfig(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) handleAddService(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req addServiceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	port, err := strconv.Atoi(strings.TrimSpace(req.LocalPort))
	if err != nil || port <= 0 {
		http.Error(w, "invalid local_port", http.StatusBadRequest)
		return
	}
	serviceID := strings.TrimSpace(req.ServiceID)
	if serviceID == "" {
		http.Error(w, "service_id is required", http.StatusBadRequest)
		return
	}

	service := protocol.Service{
		ServiceID: serviceID,
		Name:      strings.TrimSpace(req.Name),
		LocalHost: nonEmpty(strings.TrimSpace(req.LocalHost), "127.0.0.1"),
		LocalPort: port,
		Enabled:   true,
	}

	s.mu.Lock()
	replaced := false
	for i := range s.agentCfg.Services {
		if s.agentCfg.Services[i].ServiceID == service.ServiceID {
			s.agentCfg.Services[i] = service
			replaced = true
			break
		}
	}
	if !replaced {
		s.agentCfg.Services = append(s.agentCfg.Services, service)
	}
	s.mu.Unlock()

	if err := s.saveConfig(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) handleDeleteService(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var payload struct {
		ServiceID string `json:"service_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	services := s.agentCfg.Services[:0]
	for _, service := range s.agentCfg.Services {
		if service.ServiceID != payload.ServiceID {
			services = append(services, service)
		}
	}
	s.agentCfg.Services = services
	s.mu.Unlock()

	if err := s.saveConfig(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, s.snapshot())
		return
	}
	cfg := s.agentCfg
	if strings.TrimSpace(cfg.AgentSecret) == "" || strings.TrimSpace(cfg.RelayAddr) == "" {
		s.mu.Unlock()
		http.Error(w, "请先绑定中转服务", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.running = true
	s.lastError = ""
	s.startedAt = time.Now()
	s.mu.Unlock()

	go func(runCfg agent.Config) {
		err := agent.Run(ctx, runCfg)
		s.mu.Lock()
		defer s.mu.Unlock()
		if err != nil {
			s.lastError = err.Error()
		}
		s.running = false
		s.cancel = nil
	}(cfg)

	writeJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.running = false
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	writeJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) snapshot() uiState {
	s.mu.Lock()
	defer s.mu.Unlock()

	bindReady := strings.TrimSpace(s.agentCfg.AgentSecret) != "" && strings.TrimSpace(s.agentCfg.RelayAddr) != ""
	serviceCount := len(s.agentCfg.Services)
	state := uiState{
		Config:       s.agentCfg,
		Running:      s.running,
		LastError:    s.lastError,
		ConfigPath:   s.cfg.ConfigPath,
		BindReady:    bindReady,
		ServiceCount: serviceCount,
	}
	if !s.startedAt.IsZero() {
		state.StartedAt = s.startedAt.Format("2006-01-02 15:04:05")
	}
	switch {
	case !bindReady:
		state.NextStep = "先粘贴控制台里的绑定串"
	case strings.TrimSpace(s.agentCfg.AgentID) == "":
		state.NextStep = "给当前设备起一个更容易识别的名称"
	case serviceCount == 0:
		state.NextStep = "至少添加一个要暴露的本地服务"
	case !s.running:
		state.NextStep = "点击启动，让当前设备接入中转服务"
	default:
		state.NextStep = "Agent 已运行，可以回到控制台生成访问串"
	}
	return state
}

func (s *Server) saveConfig() error {
	s.mu.Lock()
	cfg := s.agentCfg
	s.mu.Unlock()
	return agent.SaveConfig(s.cfg.ConfigPath, cfg)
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

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

const guiHTML = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>4Port Agent GUI</title>
  <style>
    body { font-family: -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif; margin: 0; background: #f4f6fb; color: #111827; }
    .wrap { max-width: 1080px; margin: 0 auto; padding: 24px; }
    .hero { background: #111827; color: #fff; padding: 24px; border-radius: 16px; margin-bottom: 16px; }
    .grid { display: grid; grid-template-columns: repeat(auto-fit,minmax(280px,1fr)); gap: 16px; }
    .card { background: #fff; padding: 18px; border-radius: 16px; box-shadow: 0 8px 24px rgba(15,23,42,.08); }
    input, button { width: 100%; box-sizing: border-box; margin-top: 8px; padding: 10px 12px; border-radius: 10px; border: 1px solid #d1d5db; font-size: 14px; }
    button { background: #111827; color: #fff; cursor: pointer; }
    button.secondary { background: #fff; color: #111827; }
    .row { display: flex; gap: 8px; }
    .row > * { flex: 1; }
    code { background: #eef2ff; padding: 2px 6px; border-radius: 6px; }
    ul { padding-left: 18px; }
    .muted { color: #6b7280; }
    .status { font-size: 28px; font-weight: 700; }
    .service { display:flex; justify-content:space-between; gap:8px; align-items:center; margin-bottom:10px; }
    .service button { width: auto; margin-top: 0; }
    .notice { margin-top: 12px; padding: 12px; border-radius: 12px; background: #eef2ff; color: #3730a3; }
    .checklist { margin: 12px 0 0; padding-left: 18px; color: #d1d5db; }
    .checklist strong { color: #fff; }
    .toast { position: fixed; top: 16px; right: 16px; background: #111827; color: #fff; padding: 10px 14px; border-radius: 10px; box-shadow: 0 8px 24px rgba(15,23,42,.18); opacity: 0; pointer-events: none; transform: translateY(-6px); transition: opacity .18s ease, transform .18s ease; }
    .toast.show { opacity: 1; transform: translateY(0); }
  </style>
</head>
<body>
  <div id="toast" class="toast" aria-live="polite"></div>
  <div class="wrap">
    <div class="hero">
      <h1>4Port Agent GUI 原型</h1>
      <p>双击启动后只需要粘贴网页里复制的绑定串，再在这里添加本地服务并点击启动。</p>
      <div class="notice">下一步：<strong id="nextStep">{{.State.NextStep}}</strong></div>
      <ul class="checklist">
        <li>绑定中转：<strong id="bindReady">{{if .State.BindReady}}已完成{{else}}未完成{{end}}</strong></li>
        <li>本地服务：<strong id="serviceCount">{{.State.ServiceCount}}</strong> 个</li>
        <li>运行状态：<strong id="statusSummary">{{if .State.Running}}已启动{{else}}未启动{{end}}</strong></li>
      </ul>
    </div>

    <div class="grid">
      <section class="card">
        <h2>1. 绑定中转</h2>
        <p class="muted">把中转网页生成的绑定串完整粘贴到这里，无需手填中转 IP 或域名。</p>
        <input id="bindUrl" placeholder="粘贴绑定串，例如 http://relay.example.com/api/bind/consume?code=XXXXXX">
        <button onclick="bindRelay()">应用绑定串</button>
      </section>

      <section class="card">
        <h2>2. Agent 身份</h2>
        <p class="muted">默认用当前机器名，也可以改成你更容易识别的设备名称。</p>
        <input id="agentId" value="{{.State.Config.AgentID}}" placeholder="设备名称">
        <button onclick="saveAgentId()">保存设备名称</button>
        <p class="muted">本地配置文件：<code>{{.State.ConfigPath}}</code></p>
      </section>
    </div>

    <div class="grid" style="margin-top:16px;">
      <section class="card">
        <h2>3. Agent 状态</h2>
        <div class="status" id="runningState">{{if .State.Running}}运行中{{else}}未启动{{end}}</div>
        <p class="muted">Relay：<code id="relayAddr">{{.State.Config.RelayAddr}}</code></p>
        <p class="muted">最近错误：<span id="lastError">{{.State.LastError}}</span></p>
        <div class="row">
          <button onclick="startAgent()">启动</button>
          <button class="secondary" onclick="stopAgent()">停止</button>
        </div>
      </section>

      <section class="card">
        <h2>4. 添加本地服务</h2>
        <input id="serviceId" placeholder="服务 ID，例如 my-mysql">
        <input id="serviceName" placeholder="显示名称，例如 本地 MySQL">
        <div class="row">
          <input id="localHost" placeholder="本地地址" value="127.0.0.1">
          <input id="localPort" placeholder="本地端口，例如 3306">
        </div>
        <button onclick="addService()">保存服务</button>
      </section>
    </div>

    <section class="card" style="margin-top:16px;">
      <h2>5. 已配置服务</h2>
      <div id="serviceList">
        {{if .State.Config.Services}}
        <ul>
          {{range .State.Config.Services}}
          <li><code>{{.ServiceID}}</code> - {{.Name}} - {{.LocalHost}}:{{.LocalPort}}</li>
          {{end}}
        </ul>
        {{else}}
        <p class="muted">当前还没有服务，请先添加本地服务。</p>
        {{end}}
      </div>
    </section>
  </div>

  <script>
    async function postJSON(url, data) {
      const res = await fetch(url, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(data || {})
      });
      const text = await res.text();
      if (!res.ok) {
        showToast(text);
        throw new Error(text);
      }
      return JSON.parse(text);
    }

    async function refresh() {
      const res = await fetch('/api/state');
      const state = await res.json();
      document.getElementById('runningState').textContent = state.running ? '运行中' : '未启动';
      document.getElementById('relayAddr').textContent = state.config.relay_addr || '';
      document.getElementById('lastError').textContent = state.last_error || '';
      document.getElementById('agentId').value = state.config.agent_id || '';
      document.getElementById('nextStep').textContent = state.next_step || '';
      document.getElementById('bindReady').textContent = state.bind_ready ? '已完成' : '未完成';
      document.getElementById('serviceCount').textContent = String(state.service_count || 0);
      document.getElementById('statusSummary').textContent = state.running ? '已启动' : '未启动';

      const services = state.config.services || [];
      const el = document.getElementById('serviceList');
      if (!services.length) {
        el.innerHTML = '<p class="muted">当前还没有服务，请先添加本地服务。</p>';
      } else {
        el.innerHTML = '<ul>' + services.map(service =>
          '<li class="service"><span><code>' + service.service_id + '</code> - ' + (service.name || '') + ' - ' + service.local_host + ':' + service.local_port + '</span><button onclick="deleteService(\\'' + service.service_id + '\\')">删除</button></li>'
        ).join('') + '</ul>';
      }
    }

    async function bindRelay() {
      await postJSON('/api/bind', { bind_url: document.getElementById('bindUrl').value.trim() });
      await refresh();
      showToast('绑定串已应用');
    }

    async function saveAgentId() {
      await postJSON('/api/agent-id', { agent_id: document.getElementById('agentId').value.trim() });
      await refresh();
      showToast('设备名称已保存');
    }

    async function addService() {
      await postJSON('/api/service/add', {
        service_id: document.getElementById('serviceId').value.trim(),
        name: document.getElementById('serviceName').value.trim(),
        local_host: document.getElementById('localHost').value.trim(),
        local_port: document.getElementById('localPort').value.trim()
      });
      document.getElementById('serviceId').value = '';
      document.getElementById('serviceName').value = '';
      document.getElementById('localPort').value = '';
      await refresh();
      showToast('本地服务已保存');
    }

    async function deleteService(serviceId) {
      await postJSON('/api/service/delete', { service_id: serviceId });
      await refresh();
      showToast('本地服务已删除');
    }

    async function startAgent() {
      await postJSON('/api/start');
      await refresh();
      showToast('Agent 已启动');
    }

    async function stopAgent() {
      await postJSON('/api/stop');
      await refresh();
      showToast('Agent 已停止');
    }

    let toastTimer = null;
    function showToast(message) {
      const el = document.getElementById('toast');
      el.textContent = message;
      el.classList.add('show');
      window.clearTimeout(toastTimer);
      toastTimer = window.setTimeout(() => {
        el.classList.remove('show');
      }, 1800);
    }
  </script>
</body>
</html>`
