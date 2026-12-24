// demo는 배포 확인을 시험할 대상 서비스를 127.0.0.1에 띄운다.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bot-loop/deploy-check/demo"
	"github.com/bot-loop/deploy-check/demo/pgstore"
	"github.com/bot-loop/deploy-check/internal/neutral"
)

const (
	exitOK    = 0
	exitServe = 1
	exitUsage = 2
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// checkAddr는 demo.CheckAddr에 더해 Pod 안에서 Service가 닿는 POD_IP를 허용한다.
func checkAddr(addr, podIP string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || podIP == "" || host != podIP {
		return demo.CheckAddr(addr)
	}
	ip, err := netip.ParseAddr(podIP)
	if err != nil || !ip.Is4() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() {
		return fmt.Errorf("POD_IP %q: must be a unicast IPv4 address of this pod", podIP)
	}
	return demo.CheckAddr(net.JoinHostPort("127.0.0.1", port))
}

// run은 ctx가 끝날 때까지 서비스를 실행하고 종료 코드를 돌려준다.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) (code int) {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(neutral.Writer{W: stderr})
	addr := fs.String("addr", "", "listen address, 127.0.0.1:<port> or $POD_IP:<port> (required)")
	version := fs.String("version", "", "value of the X-Demo-Version header (required)")
	logPath := fs.String("log", "", "file to append JSON Lines event logs to")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	// 인자, 환경 변수, DB 서버에서 온 값이 오류 문구에 섞인다.
	fail := func(code int, err error) int {
		_, _ = fmt.Fprintf(stderr, "demo: %s\n", neutral.Text(err.Error()))
		return code
	}
	if fs.NArg() > 0 {
		return fail(exitUsage, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if *version == "" {
		return fail(exitUsage, errors.New("--version is required"))
	}
	if err := checkAddr(*addr, getenv("POD_IP")); err != nil {
		return fail(exitUsage, err)
	}
	mutation, err := demo.ParseMutation(getenv("DEMO_MUTATION"))
	if err != nil {
		return fail(exitUsage, err)
	}

	dropLog, err := demo.ParseLogKind(getenv("DEMO_DROP_LOG"))
	if err != nil {
		return fail(exitUsage, err)
	}

	config := demo.Config{Version: *version, Mutation: mutation, DropLog: dropLog}
	// listening을 알리기 전에 만들어 비교가 시작할 때 파일이 있게 한다.
	if *logPath != "" {
		file, err := os.OpenFile(*logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return fail(exitServe, err)
		}
		defer func() {
			if err := file.Close(); err != nil {
				code = fail(exitServe, err)
			}
		}()
		config.Log = file
	}
	// DATABASE_URL이 있는데 접속하지 못하면 저장소 없이 시작하지 않는다.
	if url := getenv("DATABASE_URL"); url != "" {
		openCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		store, err := pgstore.Open(openCtx, url)
		if err != nil {
			return fail(exitServe, err)
		}
		defer store.Close()
		config.Orders = store
	}

	ln, err := net.Listen("tcp4", *addr)
	if err != nil {
		return fail(exitServe, err)
	}
	if _, err := fmt.Fprintf(stdout, "listening %s\n", ln.Addr()); err != nil {
		return fail(exitServe, errors.Join(err, ln.Close()))
	}
	srv := &http.Server{Handler: demo.NewHandler(config), ReadHeaderTimeout: 5 * time.Second}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	select {
	case err := <-served:
		return fail(exitServe, err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fail(exitServe, errors.Join(err, srv.Close()))
	}
	return exitOK
}
