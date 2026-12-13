// release-proxy routes each new request to the current release. Reports,
// eventual rollback and process lifecycle belong to the release controller.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"
)

type releaseTargets struct {
	FrontendPort int `json:"frontendPort"`
	BackendPort  int `json:"backendPort"`
}

func validPort(port int) bool {
	return port > 1024 && port <= 65535
}

func readTargets(file string, frontendListener, backendListener int) (releaseTargets, error) {
	var target releaseTargets
	data, err := os.ReadFile(file)
	if err != nil {
		return target, err
	}
	if err := json.Unmarshal(data, &target); err != nil {
		return target, err
	}
	if !validPort(target.FrontendPort) || !validPort(target.BackendPort) ||
		target.FrontendPort == target.BackendPort ||
		target.FrontendPort == frontendListener || target.FrontendPort == backendListener ||
		target.BackendPort == frontendListener || target.BackendPort == backendListener {
		return target, errors.New("release targets must be distinct loopback ports other than the proxy listeners")
	}
	return target, nil
}

func main() {
	file := flag.String("targets", "", "path to the atomic release target file")
	frontendPort := flag.Int("frontend-port", 0, "stable frontend listener on 127.0.0.1")
	backendPort := flag.Int("backend-port", 0, "stable backend listener on 127.0.0.1")
	statusPort := flag.Int("status-port", 0, "optional loopback listener for in-flight request counts")
	flag.Parse()
	if *file == "" || !validPort(*frontendPort) || !validPort(*backendPort) || *frontendPort == *backendPort {
		log.Fatal("a targets file and two distinct loopback listener ports are required")
	}
	initial, err := readTargets(*file, *frontendPort, *backendPort)
	if err != nil {
		log.Fatalf("load initial targets: %v", err)
	}

	current := initial
	active := make(map[int]int)
	var mu sync.Mutex
	// One decision per request. Requests already proxied retain their upstream,
	// including event streams, even while the file is atomically replaced.
	handler := func(frontend bool) http.Handler {
		proxy := &httputil.ReverseProxy{
			Rewrite: func(request *httputil.ProxyRequest) {
				port := request.In.Context().Value(targetPortKey{}).(int)
				request.SetURL(&url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)})
				request.Out.Host = request.In.Host
				// The loopback reverse proxy is the trusted ingress. Its forwarded
				// information is needed for Next.js same-origin requests.
				for _, header := range []string{"X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host", "X-Forwarded-Port"} {
					if value := request.In.Header.Get(header); value != "" {
						request.Out.Header.Set(header, value)
					}
				}
			},
		}
		return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
			mu.Lock()
			if targets, err := readTargets(*file, *frontendPort, *backendPort); err == nil {
				current = targets
			}
			port := current.BackendPort
			if frontend {
				port = current.FrontendPort
			}
			active[port]++
			mu.Unlock()
			defer func() {
				mu.Lock()
				if active[port]--; active[port] == 0 {
					delete(active, port)
				}
				mu.Unlock()
			}()
			proxy.ServeHTTP(w, request.WithContext(context.WithValue(request.Context(), targetPortKey{}, port)))
		})
	}

	type listener struct {
		net.Listener
		server *http.Server
	}
	handlers := map[int]http.Handler{*frontendPort: handler(true), *backendPort: handler(false)}
	if *statusPort != 0 {
		if !validPort(*statusPort) || handlers[*statusPort] != nil ||
			*statusPort == initial.FrontendPort || *statusPort == initial.BackendPort {
			log.Fatal("status listener must use its own loopback port")
		}
		handlers[*statusPort] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/active" {
				http.NotFound(w, r)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(active)
		})
	}
	listeners := make([]listener, 0, len(handlers))
	for port, handler := range handlers {
		bind, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			log.Fatalf("listen on port %d: %v", port, err)
		}
		listeners = append(listeners, listener{bind, &http.Server{
			Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		}})
	}
	errs := make(chan error, len(listeners))
	for _, entry := range listeners {
		go func() { errs <- entry.server.Serve(entry.Listener) }()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case <-ctx.Done():
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Printf("release proxy stopped: %v", err)
		}
	}
	// Shutdown both listeners before waiting, so neither receives more traffic.
	drain, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, entry := range listeners {
		_ = entry.Listener.Close()
	}
	for _, entry := range listeners {
		if err := entry.server.Shutdown(drain); err != nil {
			_ = entry.server.Close()
		}
	}
}

type targetPortKey struct{}
