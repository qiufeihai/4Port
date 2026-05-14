package clientgui

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"fourport/internal/client"
)

type Config struct {
	ListenAddr  string
	ConfigPath  string
	OpenBrowser bool
}

type Server struct {
	cfg Config

	mu     sync.Mutex
	state  uiState
	cancel context.CancelFunc
	tmpl   *template.Template
}

type uiState struct {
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

type accessRequest struct {
	AccessURL string `json:"access_url"`
}

type accessResponse struct {
	Account     string    `json:"account"`
	RelayAddr   string    `json:"relay_addr"`
	Token       string    `json:"token"`
	ServiceID   string    `json:"service_id"`
	ServiceName string    `json:"service_name"`
	ExpiresAt   time.Time `json:"expires_at"`
}

func NewServer(cfg Config) (*Server, error) {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1:18091"
	}
	if cfg.ConfigPath == "" {
		cfg.ConfigPath = "configs/client.gui.json"
	}

	state := uiState{
		LocalHost:  "127.0.0.1",
		ConfigPath: cfg.ConfigPath,
	}
	if loaded, err := loadState(cfg.ConfigPath); err == nil {
		state = loaded
		state.ConfigPath = cfg.ConfigPath
		if state.LocalHost == "" {
			state.LocalHost = "127.0.0.1"
		}
	}

	tmpl, err := template.New("clientgui").Parse(guiHTML)
	if err != nil {
		return nil, err
	}

	return &Server{
		cfg:   cfg,
		state: state,
		tmpl:  tmpl,
	}, nil
}

func (s *Server) ListenAndServe() error {
	if err := os.MkdirAll(filepathDir(s.cfg.ConfigPath), 0o755); err != nil {
		return err
	}
	if err := s.saveState(); err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/access", s.handleAccess)
	mux.HandleFunc("/api/local-port", s.handleLocalPort)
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
	s.mu.Lock()
	data := struct {
		State uiState
	}{State: s.state}
	s.mu.Unlock()
	if err := s.tmpl.Execute(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) handleAccess(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req accessRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	accessURL := strings.TrimSpace(req.AccessURL)
	if accessURL == "" || !strings.HasPrefix(accessURL, "http") {
		http.Error(w, "access_url is required and must start with http", http.StatusBadRequest)
		return
	}

	resp, err := http.Get(accessURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		http.Error(w, "failed to consume access url", http.StatusBadGateway)
		return
	}

	var access accessResponse
	if err := json.NewDecoder(resp.Body).Decode(&access); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	s.mu.Lock()
	s.state.RelayAddr = access.RelayAddr
	s.state.Token = access.Token
	s.state.ServiceID = access.ServiceID
	s.state.ServiceName = access.ServiceName
	s.mu.Unlock()

	if err := s.saveState(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) handleLocalPort(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var payload struct {
		LocalPort string `json:"local_port"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	port := 0
	var err error
	if strings.TrimSpace(payload.LocalPort) != "" {
		port, err = strconv.Atoi(strings.TrimSpace(payload.LocalPort))
		if err != nil || port <= 0 {
			http.Error(w, "invalid local_port", http.StatusBadRequest)
			return
		}
	}

	s.mu.Lock()
	s.state.LocalPort = port
	s.mu.Unlock()

	if err := s.saveState(); err != nil {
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
	if s.state.Running {
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, s.state)
		return
	}
	if strings.TrimSpace(s.state.RelayAddr) == "" || strings.TrimSpace(s.state.Token) == "" {
		s.mu.Unlock()
		http.Error(w, "请先粘贴访问串", http.StatusBadRequest)
		return
	}

	port := s.state.LocalPort
	if port == 0 {
		var err error
		port, err = pickFreePort(s.state.LocalHost)
		if err != nil {
			s.mu.Unlock()
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.state.LocalPort = port
	}

	cfg := client.Config{
		RelayAddr:        s.state.RelayAddr,
		Token:            s.state.Token,
		LocalHost:        nonEmpty(s.state.LocalHost, "127.0.0.1"),
		LocalPort:        port,
		HeartbeatSeconds: 15,
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.state.Running = true
	s.state.LastError = ""
	s.state.StartedAt = time.Now().Format("2006-01-02 15:04:05")
	snapshot := s.state
	s.mu.Unlock()

	if err := s.saveState(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	go func(runCfg client.Config) {
		err := client.Run(ctx, runCfg)
		s.mu.Lock()
		defer s.mu.Unlock()
		if err != nil {
			s.state.LastError = err.Error()
		}
		s.state.Running = false
		s.cancel = nil
	}(cfg)

	writeJSON(w, http.StatusOK, snapshot)
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.state.Running = false
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	writeJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) snapshot() uiState {
	s.mu.Lock()
	defer s.mu.Unlock()

	state := s.state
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

func (s *Server) saveState() error {
	s.mu.Lock()
	state := s.state
	s.mu.Unlock()
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(s.cfg.ConfigPath, data, 0o644)
}

func loadState(path string) (uiState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return uiState{}, err
	}
	var state uiState
	if err := json.Unmarshal(data, &state); err != nil {
		return uiState{}, err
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
  <title>4Port Access GUI</title>
  <style>
    body { font-family: -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif; margin: 0; background: #f4f6fb; color: #111827; }
    .wrap { max-width: 1000px; margin: 0 auto; padding: 24px; }
    .hero { background: #111827; color: #fff; padding: 24px; border-radius: 16px; margin-bottom: 16px; }
    .grid { display: grid; grid-template-columns: repeat(auto-fit,minmax(280px,1fr)); gap: 16px; }
    .card { background: #fff; padding: 18px; border-radius: 16px; box-shadow: 0 8px 24px rgba(15,23,42,.08); }
    input, button { width: 100%; box-sizing: border-box; margin-top: 8px; padding: 10px 12px; border-radius: 10px; border: 1px solid #d1d5db; font-size: 14px; }
    button { background: #111827; color: #fff; cursor: pointer; }
    button.secondary { background: #fff; color: #111827; }
    .row { display: flex; gap: 8px; }
    .row > * { flex: 1; }
    code { background: #eef2ff; padding: 2px 6px; border-radius: 6px; }
    .muted { color: #6b7280; }
    .status { font-size: 28px; font-weight: 700; }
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
      <h1>4Port 访问端 GUI 原型</h1>
      <p>从中转网页复制访问串，粘贴到这里后点击启动，本地会自动映射出一个可复制的端口地址。</p>
      <div class="notice">下一步：<strong id="nextStep">{{.State.NextStep}}</strong></div>
      <ul class="checklist">
        <li>访问串：<strong id="accessReady">{{if .State.AccessReady}}已完成{{else}}未完成{{end}}</strong></li>
        <li>当前服务：<strong id="serviceSummary">{{if .State.ServiceName}}{{.State.ServiceName}}{{else}}未选择{{end}}</strong></li>
        <li>本地地址：<strong id="localAddressSummary">{{.State.LocalAddress}}</strong></li>
      </ul>
    </div>

    <div class="grid">
      <section class="card">
        <h2>1. 粘贴访问串</h2>
        <p class="muted">访问串来自中转网页的“生成访问串”按钮，无需手填 relay 地址。</p>
        <input id="accessUrl" placeholder="粘贴访问串，例如 http://relay.example.com/api/access/consume?code=XXXXXX">
        <button onclick="applyAccess()">应用访问串</button>
      </section>

      <section class="card">
        <h2>2. 连接信息</h2>
        <p class="muted">当前服务：<code id="serviceName">{{.State.ServiceName}}</code></p>
        <p class="muted">服务 ID：<code id="serviceId">{{.State.ServiceID}}</code></p>
        <p class="muted">Relay：<code id="relayAddr">{{.State.RelayAddr}}</code></p>
      </section>
    </div>

    <div class="grid" style="margin-top:16px;">
      <section class="card">
        <h2>3. 本地映射</h2>
        <p class="muted">留空则自动分配端口。启动后，应用直接连接下面的本地地址即可。</p>
        <input id="localPort" value="{{if .State.LocalPort}}{{.State.LocalPort}}{{end}}" placeholder="本地端口，留空自动分配">
        <button onclick="saveLocalPort()">保存本地端口</button>
        <p class="muted">本地地址：<code id="bindAddr">{{.State.LocalAddress}}</code></p>
        <button class="secondary" onclick="copyLocalAddress()">复制本地地址</button>
      </section>

      <section class="card">
        <h2>4. 映射状态</h2>
        <div class="status" id="runningState">{{if .State.Running}}运行中{{else}}未启动{{end}}</div>
        <p class="muted">最近错误：<span id="lastError">{{.State.LastError}}</span></p>
        <p class="muted">配置文件：<code>{{.State.ConfigPath}}</code></p>
        <div class="row">
          <button onclick="startMapping()">启动映射</button>
          <button class="secondary" onclick="stopMapping()">停止映射</button>
        </div>
      </section>
    </div>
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
      document.getElementById('serviceName').textContent = state.service_name || '';
      document.getElementById('serviceId').textContent = state.service_id || '';
      document.getElementById('relayAddr').textContent = state.relay_addr || '';
      document.getElementById('runningState').textContent = state.running ? '运行中' : '未启动';
      document.getElementById('lastError').textContent = state.last_error || '';
      document.getElementById('localPort').value = state.local_port || '';
      document.getElementById('bindAddr').textContent = state.local_address || '';
      document.getElementById('nextStep').textContent = state.next_step || '';
      document.getElementById('accessReady').textContent = state.access_ready ? '已完成' : '未完成';
      document.getElementById('serviceSummary').textContent = state.service_name || '未选择';
      document.getElementById('localAddressSummary').textContent = state.local_address || '';
    }

    async function applyAccess() {
      await postJSON('/api/access', { access_url: document.getElementById('accessUrl').value.trim() });
      await refresh();
      showToast('访问串已应用');
    }

    async function saveLocalPort() {
      await postJSON('/api/local-port', { local_port: document.getElementById('localPort').value.trim() });
      await refresh();
      showToast('本地端口已保存');
    }

    async function startMapping() {
      await postJSON('/api/start');
      await refresh();
      showToast('本地映射已启动');
    }

    async function stopMapping() {
      await postJSON('/api/stop');
      await refresh();
      showToast('本地映射已停止');
    }

    async function copyLocalAddress() {
      const value = document.getElementById('bindAddr').textContent.trim();
      if (!value) {
        showToast('当前还没有可复制的本地地址');
        return;
      }
      try {
        await navigator.clipboard.writeText(value);
        showToast('本地地址已复制');
      } catch (err) {
        showToast('复制失败，请手动复制地址');
      }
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
