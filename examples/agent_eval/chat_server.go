package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const webDir = "examples/agent_eval/web"

func prepareWeb(ctx context.Context, out io.Writer) (fs.FS, error) {
	client := os.DirFS(webDir + "/dist/client")
	_, driverErr := os.Stat(webDir + "/node_modules/playwright-core/package.json")
	if _, err := fs.Stat(client, "index.html"); err == nil && driverErr == nil {
		return client, nil
	}
	if _, err := os.Stat(webDir + "/pnpm-lock.yaml"); err != nil {
		return nil, errors.New("请在 OmniX 仓库根目录运行 go run ./examples/agent_eval -chat")
	}
	fmt.Fprintln(out, "首次启动，正在用 pnpm 安装依赖并构建对话页…")
	for _, args := range [][]string{{"install", "--frozen-lockfile"}, {"build"}} {
		cmd := exec.CommandContext(ctx, "pnpm", args...)
		cmd.Dir, cmd.Stdout, cmd.Stderr = webDir, out, out
		cmd.Env = append(cmd.Environ(), "APP_KEY=", "app_key=", "DEEPSEEK_API_KEY=", "RAGFLOW_API_KEY=", "RAGFLOW_BASE_URL=", "RAGFLOW_DATASET_IDS=", "RAGFLOW_DOCUMENT_IDS=")
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("对话页构建失败，请检查 Node.js 和 pnpm 安装及网络连接：%w", err)
		}
	}
	if _, err := fs.Stat(client, "index.html"); err != nil {
		return nil, err
	}
	return client, nil
}

func serveChat(ctx context.Context, op options, port int, out io.Writer) error {
	api, err := chatAPI(op)
	if err != nil {
		return err
	}
	client, err := prepareWeb(ctx, out)
	if err != nil {
		return err
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("无法监听 %s，可用 -port 更换端口：%w", addr, err)
	}
	srv := &http.Server{
		Handler:           chatHandler(client, api, port),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()
	fmt.Fprintf(out, "OmniX 对话测试  http://%s/  ·  Ctrl+C 退出\n选择在线模型并发送消息或运行用例会消耗 API 额度。\n", addr)
	if err := srv.Serve(ln); err != http.ErrServerClosed {
		return err
	}
	return nil
}

// Serve only the compiled SPA and a same-origin API. The local credential file
// and the rest of the evaluation directory must never be web-accessible.
func chatHandler(client fs.FS, api http.Handler, port int) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, client, "index.html")
	})
	mux.HandleFunc("GET /assets/{file}", func(w http.ResponseWriter, r *http.Request) {
		file := r.PathValue("file")
		if !fs.ValidPath(file) || strings.Contains(file, "/") || file == "." {
			http.NotFound(w, r)
			return
		}
		http.ServeFileFS(w, r, client, "assets/"+file)
	})
	mux.Handle("/api/", api)
	local := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	host := net.JoinHostPort("localhost", strconv.Itoa(port))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; frame-ancestors 'none'; object-src 'none'; form-action 'none'")
		w.Header().Set("Cache-Control", "no-store")
		origin := r.Header.Get("Origin")
		if (r.Host != local && r.Host != host) || (origin != "" && origin != "http://"+r.Host) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost {
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if r.Header.Get("X-OmniX") != "chat" || media != "application/json" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}
