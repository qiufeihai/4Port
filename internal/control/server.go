package control

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fourport/internal/auth"
	"fourport/internal/relay"
)

const sessionCookieName = "fourport_session"

type Config struct {
	ListenAddr  string
	RelayAddr   string
	AgentSecret string
	TokenSecret string
	Relay       *relay.Server
}

type Server struct {
	cfg Config

	mu        sync.Mutex
	sessions  map[string]string
	bindCodes map[string]bindCode
	accesses  map[string]accessCode
	downloads []DownloadItem
	indexTmpl *template.Template
	assetsDir string
}

type bindCode struct {
	Code        string    `json:"code"`
	Account     string    `json:"account"`
	RelayAddr   string    `json:"relay_addr"`
	AgentSecret string    `json:"agent_secret"`
	ConsumeURL  string    `json:"bind_url"`
	CreatedAt   time.Time `json:"created_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type accessCode struct {
	Code        string    `json:"code"`
	Account     string    `json:"account"`
	RelayAddr   string    `json:"relay_addr"`
	Token       string    `json:"token"`
	ServiceID   string    `json:"service_id"`
	ServiceName string    `json:"service_name"`
	ConsumeURL  string    `json:"access_url"`
	CreatedAt   time.Time `json:"created_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type DownloadItem struct {
	Name        string
	Description string
	Href        string
	Kind        string
	Platform    string
	Arch        string
	Desktop     bool
	Recommended bool
	SizeText    string
	UpdatedAt   string
}

type pageData struct {
	Account                string
	Relay                  string
	State                  relay.Snapshot
	Bind                   *bindCode
	IsMobileAccess         bool
	RecommendedPlatformKey string
	RecommendedPlatform    string
	RecommendedArch        string
	ClientFiles            []DownloadItem
	CompatibilityFiles     []DownloadItem
	AdminFiles             []DownloadItem
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func NewServer(cfg Config) (*Server, error) {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = ":8080"
	}
	if cfg.RelayAddr == "" {
		cfg.RelayAddr = "127.0.0.1:9000"
	}
	if cfg.Relay == nil {
		return nil, fmt.Errorf("relay server is required")
	}

	indexTmpl, err := template.New("index").Parse(indexHTML)
	if err != nil {
		return nil, err
	}

	return &Server{
		cfg:       cfg,
		sessions:  make(map[string]string),
		bindCodes: make(map[string]bindCode),
		accesses:  make(map[string]accessCode),
		downloads: []DownloadItem{
			{Name: "Windows 客户端", Description: "单文件 GUI 占位包", Href: "/downloads/placeholders/4port-client-windows.txt", Kind: "client", Platform: "windows"},
			{Name: "macOS 客户端", Description: "单文件 GUI 占位包", Href: "/downloads/placeholders/4port-client-macos.txt", Kind: "client", Platform: "macos"},
		},
		indexTmpl: indexTmpl,
		assetsDir: filepath.Join("docs", "downloads"),
	}, nil
}

func (s *Server) ListenAndServe() error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/login", s.handleLogin)
	mux.HandleFunc("/logout", s.handleLogout)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/bind/new", s.handleNewBindCode)
	mux.HandleFunc("/api/bind/consume", s.handleConsumeBindCode)
	mux.HandleFunc("/api/access/new", s.handleNewAccessCode)
	mux.HandleFunc("/api/access/consume", s.handleConsumeAccessCode)
	mux.Handle("/downloads/release/", http.StripPrefix("/downloads/release/", http.FileServer(http.Dir("release"))))
	mux.Handle("/downloads/placeholders/", http.StripPrefix("/downloads/placeholders/", http.FileServer(http.Dir(s.assetsDir))))

	server := &http.Server{
		Addr:              s.cfg.ListenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	return server.ListenAndServe()
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	account, _ := s.accountFromRequest(r)
	var bind *bindCode
	if account != "" {
		if current, ok := s.latestBindCode(account); ok {
			bind = &current
		}
	}

	isMobileAccess := isMobileUserAgent(r.UserAgent())
	recommendedPlatform, recommendedArch := detectPlatformAndArch(r.UserAgent())
	clientFiles, compatibilityFiles, adminFiles := splitDownloads(s.availableDownloads(), recommendedPlatform, recommendedArch)
	data := pageData{
		Account:                account,
		Relay:                  s.cfg.RelayAddr,
		State:                  s.cfg.Relay.Snapshot(),
		Bind:                   bind,
		IsMobileAccess:         isMobileAccess,
		RecommendedPlatformKey: recommendedPlatform,
		RecommendedPlatform:    recommendedPlatformLabel(recommendedPlatform),
		RecommendedArch:        recommendedArchLabel(recommendedArch),
		ClientFiles:            clientFiles,
		CompatibilityFiles:     compatibilityFiles,
		AdminFiles:             adminFiles,
	}
	if err := s.indexTmpl.Execute(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Username) == "" || strings.TrimSpace(req.Password) == "" {
		http.Error(w, "username and password are required", http.StatusBadRequest)
		return
	}

	token, err := randomToken(24)
	if err != nil {
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}

	s.mu.Lock()
	s.sessions[token] = req.Username
	s.mu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"account": req.Username,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(sessionCookieName)
	if err == nil {
		s.mu.Lock()
		delete(s.sessions, cookie.Value)
		s.mu.Unlock()
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	account, ok := s.accountFromRequest(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"account": account,
		"relay":   s.cfg.RelayAddr,
		"state":   s.cfg.Relay.Snapshot(),
	})
}

func (s *Server) handleNewBindCode(w http.ResponseWriter, r *http.Request) {
	account, ok := s.accountFromRequest(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	codeValue, err := randomCode(6)
	if err != nil {
		http.Error(w, "failed to create bind code", http.StatusInternalServerError)
		return
	}

	code := bindCode{
		Code:        codeValue,
		Account:     account,
		RelayAddr:   s.cfg.RelayAddr,
		AgentSecret: s.cfg.AgentSecret,
		ConsumeURL:  controlBaseURL(r) + "/api/bind/consume?code=" + codeValue,
		CreatedAt:   time.Now(),
		ExpiresAt:   time.Now().Add(10 * time.Minute),
	}

	s.mu.Lock()
	s.bindCodes[code.Code] = code
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, code)
}

func (s *Server) handleConsumeBindCode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	codeValue := strings.TrimSpace(r.URL.Query().Get("code"))
	if codeValue == "" {
		http.Error(w, "code is required", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	code, ok := s.bindCodes[codeValue]
	if ok && time.Now().After(code.ExpiresAt) {
		delete(s.bindCodes, codeValue)
		ok = false
	}
	s.mu.Unlock()

	if !ok {
		http.Error(w, "bind code not found or expired", http.StatusNotFound)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"account":      code.Account,
		"relay_addr":   code.RelayAddr,
		"agent_secret": code.AgentSecret,
		"expires_at":   code.ExpiresAt,
	})
}

func (s *Server) handleNewAccessCode(w http.ResponseWriter, r *http.Request) {
	account, ok := s.accountFromRequest(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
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
	serviceID := strings.TrimSpace(payload.ServiceID)
	if serviceID == "" {
		http.Error(w, "service_id is required", http.StatusBadRequest)
		return
	}

	snapshot := s.cfg.Relay.Snapshot()
	var serviceName string
	found := false
	for _, item := range snapshot.Services {
		if item.ServiceID == serviceID {
			serviceName = item.Name
			found = true
			break
		}
	}
	if !found {
		http.Error(w, "service not found", http.StatusNotFound)
		return
	}

	token, err := auth.Sign(auth.TokenClaims{
		ServiceID:      serviceID,
		Subject:        account,
		ExpireAt:       time.Now().Add(time.Hour).Unix(),
		MaxConnections: 1,
	}, s.cfg.TokenSecret)
	if err != nil {
		http.Error(w, "failed to create access token", http.StatusInternalServerError)
		return
	}

	codeValue, err := randomCode(6)
	if err != nil {
		http.Error(w, "failed to create access code", http.StatusInternalServerError)
		return
	}

	code := accessCode{
		Code:        codeValue,
		Account:     account,
		RelayAddr:   s.cfg.RelayAddr,
		Token:       token,
		ServiceID:   serviceID,
		ServiceName: serviceName,
		ConsumeURL:  controlBaseURL(r) + "/api/access/consume?code=" + url.QueryEscape(codeValue),
		CreatedAt:   time.Now(),
		ExpiresAt:   time.Now().Add(10 * time.Minute),
	}

	s.mu.Lock()
	s.accesses[code.Code] = code
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, code)
}

func (s *Server) handleConsumeAccessCode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	codeValue := strings.TrimSpace(r.URL.Query().Get("code"))
	if codeValue == "" {
		http.Error(w, "code is required", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	code, ok := s.accesses[codeValue]
	if ok && time.Now().After(code.ExpiresAt) {
		delete(s.accesses, codeValue)
		ok = false
	}
	s.mu.Unlock()

	if !ok {
		http.Error(w, "access code not found or expired", http.StatusNotFound)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"account":      code.Account,
		"relay_addr":   code.RelayAddr,
		"token":        code.Token,
		"service_id":   code.ServiceID,
		"service_name": code.ServiceName,
		"expires_at":   code.ExpiresAt,
	})
}

func (s *Server) accountFromRequest(r *http.Request) (string, bool) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return "", false
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	account, ok := s.sessions[cookie.Value]
	return account, ok
}

func (s *Server) latestBindCode(account string) (bindCode, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var latest bindCode
	var found bool
	for codeValue, code := range s.bindCodes {
		if time.Now().After(code.ExpiresAt) {
			delete(s.bindCodes, codeValue)
			continue
		}
		if code.Account != account {
			continue
		}
		if !found || code.CreatedAt.After(latest.CreatedAt) {
			latest = code
			found = true
		}
	}
	return latest, found
}

func (s *Server) availableDownloads() []DownloadItem {
	items, err := scanReleaseDownloads("release")
	if err != nil || len(items) == 0 {
		return s.downloads
	}
	return items
}

func scanReleaseDownloads(root string) ([]DownloadItem, error) {
	targets, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}

	var items []DownloadItem
	for _, target := range targets {
		if !target.IsDir() {
			continue
		}
		targetName := target.Name()
		files, err := os.ReadDir(filepath.Join(root, targetName))
		if err != nil {
			return nil, err
		}
		present := make(map[string]struct{}, len(files))
		for _, file := range files {
			present[file.Name()] = struct{}{}
		}
		for _, file := range files {
			if file.IsDir() {
				continue
			}
			name := file.Name()
			if name == "README.txt" {
				continue
			}
			if shouldSkipReleaseFile(targetName, name, present) {
				continue
			}

			displayName, ok := releaseDisplayName(name, targetName)
			if !ok {
				continue
			}
			info, err := file.Info()
			if err != nil {
				return nil, err
			}
			kind := "client"
			if strings.HasPrefix(name, "4port-relay") {
				kind = "admin"
			}
			description := "真实单文件构建产物"
			isDesktop := strings.Contains(name, "-desktop")
			if isDesktop {
				description = "Wails 原生桌面窗口版"
			}
			if strings.HasSuffix(name, ".dmg") {
				description = "macOS 安装包"
			}
			items = append(items, DownloadItem{
				Name:        displayName,
				Description: description,
				Href:        "/downloads/release/" + targetName + "/" + name,
				Kind:        kind,
				Platform:    platformFromTarget(targetName),
				Arch:        archFromTarget(targetName),
				Desktop:     isDesktop,
				SizeText:    humanSize(info.Size()),
				UpdatedAt:   info.ModTime().Format("2006-01-02 15:04"),
			})
		}
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].Name < items[j].Name
	})
	return items, nil
}

func shouldSkipReleaseFile(targetName, fileName string, present map[string]struct{}) bool {
	if !strings.HasPrefix(targetName, "darwin-") {
		return false
	}
	if !strings.HasSuffix(fileName, "-desktop") {
		return false
	}
	_, ok := present[fileName+".dmg"]
	return ok
}

func releaseDisplayName(fileName, target string) (string, bool) {
	switch {
	case strings.HasPrefix(fileName, "4port-agent-desktop"):
		return "Agent Desktop - " + target, true
	case strings.HasPrefix(fileName, "4port-access-desktop"):
		return "访问端 Desktop - " + target, true
	case strings.HasPrefix(fileName, "4port-agent"):
		return "Agent Web GUI - " + target, true
	case strings.HasPrefix(fileName, "4port-access"):
		return "访问端 Web GUI - " + target, true
	case strings.HasPrefix(fileName, "4port-relay"):
		return "Relay 服务端 - " + target, true
	default:
		return "", false
	}
}

func splitDownloads(items []DownloadItem, recommendedPlatform, recommendedArch string) ([]DownloadItem, []DownloadItem, []DownloadItem) {
	var clientFiles []DownloadItem
	var compatibilityFiles []DownloadItem
	var adminFiles []DownloadItem
	for _, item := range items {
		if item.Kind == "admin" {
			adminFiles = append(adminFiles, item)
			continue
		}
		item.Recommended = recommendedPlatform != "" && item.Platform == recommendedPlatform &&
			(recommendedArch == "" || item.Arch == recommendedArch)
		if item.Desktop {
			clientFiles = append(clientFiles, item)
			continue
		}
		compatibilityFiles = append(compatibilityFiles, item)
	}
	sort.SliceStable(clientFiles, func(i, j int) bool {
		leftScore := recommendationScore(clientFiles[i], recommendedPlatform, recommendedArch)
		rightScore := recommendationScore(clientFiles[j], recommendedPlatform, recommendedArch)
		if leftScore != rightScore {
			return leftScore > rightScore
		}
		if clientFiles[i].Desktop != clientFiles[j].Desktop {
			return clientFiles[i].Desktop
		}
		return clientFiles[i].Name < clientFiles[j].Name
	})
	sort.SliceStable(compatibilityFiles, func(i, j int) bool {
		leftScore := recommendationScore(compatibilityFiles[i], recommendedPlatform, recommendedArch)
		rightScore := recommendationScore(compatibilityFiles[j], recommendedPlatform, recommendedArch)
		if leftScore != rightScore {
			return leftScore > rightScore
		}
		return compatibilityFiles[i].Name < compatibilityFiles[j].Name
	})
	if len(clientFiles) == 0 {
		clientFiles = compatibilityFiles
		compatibilityFiles = nil
	}
	return clientFiles, compatibilityFiles, adminFiles
}

func humanSize(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(size)/float64(div), "KMGTPE"[exp])
}

func detectPlatformAndArch(userAgent string) (string, string) {
	ua := strings.ToLower(userAgent)
	platform := ""
	switch {
	case strings.Contains(ua, "windows"):
		platform = "windows"
	case strings.Contains(ua, "macintosh"), strings.Contains(ua, "mac os x"):
		platform = "macos"
	}
	arch := ""
	switch {
	case strings.Contains(ua, "aarch64"), strings.Contains(ua, "arm64"):
		arch = "arm64"
	case strings.Contains(ua, "x86_64"), strings.Contains(ua, "win64"), strings.Contains(ua, "x64"),
		strings.Contains(ua, "intel"):
		arch = "amd64"
	}
	return platform, arch
}

func isMobileUserAgent(userAgent string) bool {
	ua := strings.ToLower(userAgent)
	return strings.Contains(ua, "iphone") ||
		strings.Contains(ua, "ipad") ||
		strings.Contains(ua, "android") ||
		strings.Contains(ua, "mobile")
}

func recommendedPlatformLabel(platform string) string {
	switch platform {
	case "windows":
		return "Windows"
	case "macos":
		return "macOS"
	default:
		return ""
	}
}

func recommendedArchLabel(arch string) string {
	switch arch {
	case "arm64":
		return "arm64"
	case "amd64":
		return "amd64"
	default:
		return ""
	}
}

func platformFromTarget(target string) string {
	switch {
	case strings.HasPrefix(target, "windows-"):
		return "windows"
	case strings.HasPrefix(target, "darwin-"):
		return "macos"
	default:
		return ""
	}
}

func archFromTarget(target string) string {
	switch {
	case strings.HasSuffix(target, "-arm64"):
		return "arm64"
	case strings.HasSuffix(target, "-amd64"):
		return "amd64"
	default:
		return ""
	}
}

func recommendationScore(item DownloadItem, recommendedPlatform, recommendedArch string) int {
	if recommendedPlatform == "" || item.Platform != recommendedPlatform {
		return 0
	}
	if recommendedArch != "" && item.Arch == recommendedArch {
		return 2
	}
	return 1
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func randomToken(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func randomCode(size int) (string, error) {
	token, err := randomToken(size)
	if err != nil {
		return "", err
	}
	return strings.ToUpper(token[:size]), nil
}

func controlBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

const indexHTML = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>4Port 控制台</title>
  <style>
    :root { color-scheme: light; }
    body { font-family: -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif; margin: 0; background: #f5f7fb; color: #111827; }
    .wrap { max-width: 1100px; margin: 0 auto; padding: 24px; }
    .hero { background: #111827; color: #fff; border-radius: 16px; padding: 24px; margin-bottom: 20px; }
    .hero p { margin: 8px 0 0; color: #d1d5db; }
    .grid { display: grid; grid-template-columns: repeat(auto-fit,minmax(280px,1fr)); gap: 16px; }
    .card { background: #fff; border-radius: 16px; padding: 18px; box-shadow: 0 8px 24px rgba(15,23,42,.08); }
    h1,h2,h3 { margin: 0 0 12px; }
    .muted { color: #6b7280; }
    .stat { font-size: 28px; font-weight: 700; }
    .row { display: flex; gap: 8px; flex-wrap: wrap; }
    input, button { font-size: 14px; border-radius: 10px; border: 1px solid #d1d5db; padding: 10px 12px; }
    input { flex: 1; min-width: 0; }
    button { cursor: pointer; background: #111827; color: #fff; border-color: #111827; }
    button.secondary { background: #fff; color: #111827; }
    ul { margin: 0; padding-left: 18px; }
    code { background: #eef2ff; padding: 2px 6px; border-radius: 6px; }
    .downloads { display: grid; gap: 12px; }
    .download-item { border: 1px solid #e5e7eb; border-radius: 12px; padding: 12px; }
    .download-title { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
    .download-meta { display: flex; gap: 12px; flex-wrap: wrap; margin-top: 8px; color: #6b7280; font-size: 13px; }
    .download-actions { display: flex; gap: 8px; flex-wrap: wrap; margin-top: 10px; }
    .download-actions a { display: inline-block; }
    .section-note { margin-top: 12px; font-size: 13px; color: #6b7280; }
    .pill { display: inline-block; background: #e0f2fe; color: #075985; padding: 4px 8px; border-radius: 999px; font-size: 12px; }
    .pill.recommended { background: #dcfce7; color: #166534; }
    .notice { margin-top: 12px; padding: 12px; border-radius: 12px; background: #fff7ed; color: #9a3412; border: 1px solid #fdba74; }
    details.compatibility { margin-top: 14px; border: 1px dashed #d1d5db; border-radius: 12px; padding: 10px 12px; }
    details.compatibility summary { cursor: pointer; color: #374151; font-weight: 600; }
    details.compatibility[open] summary { margin-bottom: 10px; }
    .toast { position: fixed; top: 16px; right: 16px; background: #111827; color: #fff; padding: 10px 14px; border-radius: 10px; box-shadow: 0 8px 24px rgba(15,23,42,.18); opacity: 0; pointer-events: none; transform: translateY(-6px); transition: opacity .18s ease, transform .18s ease; }
    .toast.show { opacity: 1; transform: translateY(0); }
  </style>
</head>
<body>
  <div id="toast" class="toast" aria-live="polite"></div>
  <div class="wrap">
    <div class="hero">
      <h1>4Port 控制台</h1>
      <p>网页完成登录、下载客户端、生成绑定码，客户端双击启动后只输入绑定码即可接入当前中转服务。</p>
    </div>

    <div class="grid">
      <section class="card">
        <h2>1. 登录控制台</h2>
        {{if .Account}}
        <p>当前账号：<strong>{{.Account}}</strong></p>
        <p class="muted">当前中转地址：<code>{{.Relay}}</code></p>
        <form action="/logout" method="post">
          <button class="secondary" type="submit">退出登录</button>
        </form>
        {{else}}
        <p class="muted">第一版为最小账号登录，占位校验仅要求用户名和密码非空。</p>
        <div class="row">
          <input id="username" placeholder="用户名">
          <input id="password" type="password" placeholder="密码">
          <button type="button" onclick="login()">登录</button>
        </div>
        {{end}}
      </section>

      <section class="card downloads">
        <h2>2. 下载客户端</h2>
        <p class="muted">普通用户默认直接下载下面的 Desktop 客户端即可。旧的本地 Web GUI 只作为兼容备用，不再放在主下载列表里。relay 服务端默认收进管理员工具区。</p>
        {{if .IsMobileAccess}}
        <div class="notice">当前看起来是移动设备访问。客户端仍建议在桌面设备上下载和运行，请改用 Windows 或 macOS 浏览器打开本页面。</div>
        {{end}}
        {{if .RecommendedPlatform}}
        <p class="section-note">已按当前设备优先推荐 {{.RecommendedPlatform}}{{if .RecommendedArch}} {{.RecommendedArch}}{{end}} 客户端。</p>
        {{end}}
        {{range .ClientFiles}}
        <div class="download-item">
          <div class="download-title">
            <strong>{{.Name}}</strong>
            <div class="row">
              {{if .Recommended}}<span class="pill recommended">当前设备推荐</span>{{else if eq .Platform $.RecommendedPlatformKey}}<span class="pill">当前平台</span>{{end}}
              {{if .Desktop}}<span class="pill recommended">桌面版优先</span>{{end}}
              {{if .SizeText}}<span class="pill">{{.SizeText}}</span>{{end}}
            </div>
          </div>
          <div class="muted">{{.Description}}</div>
          <div class="download-meta">
            {{if .UpdatedAt}}<span>更新时间：{{.UpdatedAt}}</span>{{end}}
            <span><code>{{.Href}}</code></span>
          </div>
          <div class="download-actions">
            <a href="{{.Href}}">下载 {{.Name}}</a>
            <button type="button" class="secondary" onclick="copyText('{{.Href}}')">复制链接</button>
          </div>
        </div>
        {{end}}
        {{if .CompatibilityFiles}}
        <details class="compatibility">
          <summary>兼容备用：旧版本地 Web GUI</summary>
          <p class="section-note">只有在你暂时不想使用 Wails Desktop，或需要保留旧的浏览器承载式本地界面时，再展开这里下载。</p>
        {{range .CompatibilityFiles}}
        <div class="download-item">
          <div class="download-title">
            <strong>{{.Name}}</strong>
            <div class="row">
              {{if .Recommended}}<span class="pill">当前设备匹配</span>{{else if eq .Platform $.RecommendedPlatformKey}}<span class="pill">当前平台</span>{{end}}
              <span class="pill">兼容备用</span>
              {{if .SizeText}}<span class="pill">{{.SizeText}}</span>{{end}}
            </div>
          </div>
          <div class="muted">{{.Description}}</div>
          <div class="download-meta">
            {{if .UpdatedAt}}<span>更新时间：{{.UpdatedAt}}</span>{{end}}
            <span><code>{{.Href}}</code></span>
          </div>
          <div class="download-actions">
            <a href="{{.Href}}">下载 {{.Name}}</a>
            <button type="button" class="secondary" onclick="copyText('{{.Href}}')">复制链接</button>
          </div>
        </div>
        {{end}}
        </details>
        {{end}}
        {{if .AdminFiles}}
        <p class="section-note">管理员工具</p>
        {{range .AdminFiles}}
        <div class="download-item">
          <div class="download-title">
            <strong>{{.Name}}</strong>
            {{if .SizeText}}<span class="pill">{{.SizeText}}</span>{{end}}
          </div>
          <div class="muted">{{.Description}}</div>
          <div class="download-meta">
            {{if .UpdatedAt}}<span>更新时间：{{.UpdatedAt}}</span>{{end}}
            <span><code>{{.Href}}</code></span>
          </div>
          <div class="download-actions">
            <a href="{{.Href}}">下载 {{.Name}}</a>
            <button type="button" class="secondary" onclick="copyText('{{.Href}}')">复制链接</button>
          </div>
        </div>
        {{end}}
        {{end}}
      </section>
    </div>

    <div class="grid" style="margin-top:16px;">
      <section class="card">
        <h2>3. 生成绑定码</h2>
        {{if .Account}}
          {{if .Bind}}
          <p>当前绑定码：<span class="pill">{{.Bind.Code}}</span></p>
          <p class="muted">绑定串：<code>{{.Bind.ConsumeURL}}</code></p>
          <p class="muted">有效期至：{{.Bind.ExpiresAt.Format "2006-01-02 15:04:05"}}</p>
          {{else}}
          <p class="muted">生成绑定码后，客户端只输入这一串码即可自动知道中转地址。</p>
          {{end}}
          <button type="button" onclick="newBindCode()">生成新的绑定码</button>
          <pre id="bindResult" class="muted"></pre>
        {{else}}
          <p class="muted">请先登录，再为 Agent 或访问端生成绑定码。</p>
        {{end}}
      </section>

      <section class="card">
        <h2>4. 在线状态</h2>
        <div class="stat">{{len .State.Agents}}</div>
        <p class="muted">在线 Agent 数量</p>
        <div class="stat">{{len .State.Services}}</div>
        <p class="muted">当前在线服务数量</p>
        <div class="stat">{{.State.ActiveStreams}}</div>
        <p class="muted">活动流数量</p>
      </section>
    </div>

    <div class="grid" style="margin-top:16px;">
      <section class="card">
        <h3>在线 Agent</h3>
        {{if .State.Agents}}
        <ul>
          {{range .State.Agents}}
          <li><code>{{.AgentID}}</code>，服务数 {{.ServiceCount}}</li>
          {{end}}
        </ul>
        {{else}}
        <p class="muted">当前还没有 Agent 接入。</p>
        {{end}}
      </section>

      <section class="card">
        <h3>在线服务</h3>
        {{if .State.Services}}
        <ul>
          {{range .State.Services}}
          <li><code>{{.ServiceID}}</code>（{{.Name}}） 来自 <code>{{.AgentID}}</code> <button type="button" onclick="newAccess('{{.ServiceID}}')">生成访问串</button></li>
          {{end}}
        </ul>
        <pre id="accessResult" class="muted"></pre>
        {{else}}
        <p class="muted">当前还没有已声明的服务。</p>
        {{end}}
      </section>
    </div>
  </div>

  <script>
    async function login() {
      const username = document.getElementById('username').value.trim();
      const password = document.getElementById('password').value.trim();
      const res = await fetch('/login', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ username, password })
      });
      if (!res.ok) {
        alert(await res.text());
        return;
      }
      location.reload();
    }

    async function newBindCode() {
      const res = await fetch('/api/bind/new', { method: 'POST' });
      const text = await res.text();
      if (!res.ok) {
        alert(text);
        return;
      }
      document.getElementById('bindResult').textContent = text;
      location.reload();
    }

    async function newAccess(serviceId) {
      const res = await fetch('/api/access/new', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ service_id: serviceId })
      });
      const text = await res.text();
      if (!res.ok) {
        alert(text);
        return;
      }
      document.getElementById('accessResult').textContent = text;
    }

    async function copyText(text) {
      const full = new URL(text, window.location.origin).toString();
      try {
        await navigator.clipboard.writeText(full);
        showToast('已复制下载链接');
      } catch (err) {
        showToast('复制失败，请手动复制链接');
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
