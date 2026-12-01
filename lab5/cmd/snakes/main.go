package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"snakes/internal/node"
	"snakes/internal/webui"
	"syscall"
	"time"

	"golang.org/x/net/netutil"
)

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run() error {
	httpAddr := flag.String("http", "127.0.0.1:8080", "адрес локального веб-интерфейса")
	udpAddr := flag.String("udp", ":0", "локальный адрес игрового IPv4 UDP-сокета")
	catalog := flag.String("catalog", node.DefaultCatalog, "IPv4 адрес или имя сервера каталога")
	noMulticast := flag.Bool("no-multicast", false, "отключить локальное multicast-обнаружение")
	noBrowser := flag.Bool("no-browser", false, "не открывать браузер автоматически")
	flag.Parse()
	if flag.NArg() != 0 {
		return fmt.Errorf("неизвестные аргументы: %v", flag.Args())
	}
	addr, err := net.ResolveTCPAddr("tcp4", *httpAddr)
	if err != nil || addr.IP == nil || !addr.IP.IsLoopback() {
		return fmt.Errorf("-http должен указывать локальный IPv4 адрес (например 127.0.0.1:8080)")
	}
	listener, err := net.ListenTCP("tcp4", addr)
	if err != nil {
		return fmt.Errorf("открыть веб-интерфейс: %w", err)
	}
	defer listener.Close()
	n, err := node.New(node.Options{Listen: *udpAddr, Catalog: *catalog, DisableMulticast: *noMulticast})
	if err != nil {
		return err
	}
	defer n.Close()
	// HTTP/1 with a fixed connection budget keeps browser tabs/clients from
	// growing the number of active handlers without bound.
	server := &http.Server{
		Handler: webui.Handler(n), ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second,
		IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8 << 10,
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(netutil.LimitListener(listener, 16)) }()
	url := "http://" + listener.Addr().String()
	fmt.Printf("Змейка по сети — %s\nUDP: %s\nДля завершения нажмите Ctrl+C.\n", url, n.Snapshot().Endpoint)
	if !*noBrowser {
		if err := openBrowser(url); err != nil {
			log.Printf("Откройте %s в браузере: %v", url, err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		leaveCtx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		_ = n.Command(leaveCtx, node.Command{Action: "leave"})
		cancel()
		// Leave performs the bounded network handover asynchronously. Let the
		// node finish it before closing its sockets.
		deadline := time.Now().Add(1200 * time.Millisecond)
		for n.Snapshot().Session != nil && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return server.Shutdown(shutdownCtx)
}
