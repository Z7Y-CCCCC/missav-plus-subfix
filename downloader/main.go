package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func setCORSHeaders(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
	} else {
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
	w.Header().Set("Access-Control-Allow-Private-Network", "true")
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func openInExplorer(targetPath string, selectFile bool) {
	if runtime.GOOS != "windows" {
		return
	}
	if selectFile {
		_ = exec.Command("explorer.exe", "/select,"+targetPath).Start()
	} else {
		_ = exec.Command("explorer.exe", targetPath).Start()
	}
}

func main() {
	port := flag.Int("port", 18765, "local listen port on 127.0.0.1")
	openUI := flag.Bool("open", false, "open download manager web UI on start")
	flag.Parse()

	exePath, err := os.Executable()
	baseDir := "."
	if err == nil {
		baseDir = filepath.Dir(exePath)
	}
	dm := NewDownloadManager(baseDir)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		setCORSHeaders(w, r)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(dashboardHTML))
	})

	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		setCORSHeaders(w, r)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		cfg := dm.GetConfig()
		_, proxyLabel := dm.resolveProxyURL(cfg)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"version":       "1.0.0",
			"ffmpeg":        dm.ffmpegPath != "",
			"downloadDir":   cfg.DownloadDir,
			"concurrency":   cfg.Concurrency,
			"proxyMode":     cfg.ProxyMode,
			"proxyDetected": proxyLabel,
			"defaultSubMode": cfg.DefaultSubMode,
		})
	})

	mux.HandleFunc("/api/config", func(w http.ResponseWriter, r *http.Request) {
		setCORSHeaders(w, r)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, dm.GetConfig())
			return
		}
		if r.Method == http.MethodPost {
			var cfg AppConfig
			if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的 JSON 参数"})
				return
			}
			writeJSON(w, http.StatusOK, dm.UpdateConfig(cfg))
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	})

	mux.HandleFunc("/api/open-dir", func(w http.ResponseWriter, r *http.Request) {
		setCORSHeaders(w, r)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		cfg := dm.GetConfig()
		_ = os.MkdirAll(cfg.DownloadDir, 0o755)
		openInExplorer(cfg.DownloadDir, false)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	mux.HandleFunc("/api/tasks", func(w http.ResponseWriter, r *http.Request) {
		setCORSHeaders(w, r)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, dm.ListTasks())
			return
		}
		if r.Method == http.MethodPost {
			var req CreateTaskRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
				return
			}
			task, err := dm.CreateTask(req)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, task)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	})

	mux.HandleFunc("/api/tasks/", func(w http.ResponseWriter, r *http.Request) {
		setCORSHeaders(w, r)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		trimmed := strings.TrimPrefix(r.URL.Path, "/api/tasks/")
		parts := strings.Split(strings.Trim(trimmed, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			http.NotFound(w, r)
			return
		}
		id := parts[0]
		action := ""
		if len(parts) > 1 {
			action = parts[1]
		}
		switch action {
		case "":
			if r.Method == http.MethodGet {
				if t, ok := dm.GetTask(id); ok {
					writeJSON(w, http.StatusOK, t)
					return
				}
				http.NotFound(w, r)
				return
			}
			if r.Method == http.MethodDelete {
				if err := dm.CancelOrDeleteTask(id, true); err != nil {
					writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
					return
				}
				writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
				return
			}
		case "pause":
			if err := dm.PauseTask(id); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		case "resume":
			if err := dm.ResumeTask(id); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		case "cancel":
			if err := dm.CancelOrDeleteTask(id, false); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		case "delete":
			if err := dm.CancelOrDeleteTask(id, true); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		case "reveal":
			if t, ok := dm.GetTask(id); ok && t.OutputPath != "" {
				openInExplorer(t.OutputPath, true)
				writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
				return
			}
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "文件尚未生成"})
			return
		}
		http.NotFound(w, r)
	})

	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	cfg := dm.GetConfig()
	_, proxyLabel := dm.resolveProxyURL(cfg)
	fmt.Println("====================================================")
	fmt.Printf("  MissAV 本地高速多连接下载引擎已启动\n")
	fmt.Printf("  管理面板: http://%s/\n", addr)
	fmt.Printf("  下载目录: %s\n", cfg.DownloadDir)
	fmt.Printf("  并发线程: %d 独立 HTTP/1.1 TCP 通道\n", cfg.Concurrency)
	fmt.Printf("  网络通道: %s\n", proxyLabel)
	fmt.Printf("  FFmpeg  : %s\n", func() string {
		if dm.ffmpegPath != "" {
			return dm.ffmpegPath
		}
		return "未检测到（将输出 .ts + 同名 .srt）"
	}())
	fmt.Println("====================================================")
	fmt.Println("  保持本窗口运行，在 MissAV 网页点「下载」即可满速后台下载并自动焊字幕！")

	if *openUI && runtime.GOOS == "windows" {
		_ = exec.Command("cmd", "/c", "start", fmt.Sprintf("http://%s/", addr)).Start()
	}

	log.Fatal(http.ListenAndServe(addr, mux))
}
