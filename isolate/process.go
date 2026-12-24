package isolate

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bot-loop/deploy-check/internal/neutral"
)

// maxLine은 주소를 알리는 첫 줄의 상한이다.
const maxLine = 1 << 10

// process는 띄운 대상 프로그램이다.
type process struct {
	cmd    *exec.Cmd
	home   string
	out    *os.File
	first  chan string   // stdout 첫 줄. 줄 없이 끝나면 ""
	exited chan struct{} // 프로세스가 끝나면 닫힘
}

// start는 셸 없이 프로그램을 띄운다. 관리 접속 정보가 넘어가지 않게 환경 변수는 네 개만 준다.
// stderr에는 접속 정보가 섞일 수 있어 버린다.
func start(program string, args []string, databaseURL string) (_ *process, err error) {
	home, err := os.MkdirTemp("", "deploycheck-home-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(home))
		}
	}()
	out, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(program, args...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"TMPDIR=" + os.TempDir(),
		"HOME=" + home,
		"DATABASE_URL=" + databaseURL,
	}
	cmd.Stdout = in
	err = errors.Join(cmd.Start(), in.Close())
	if err != nil {
		if cmd.Process != nil {
			err = errors.Join(err, cmd.Process.Kill(), cmd.Wait())
		}
		return nil, errors.Join(err, out.Close())
	}
	p := &process{cmd: cmd, home: home, out: out, first: make(chan string, 1), exited: make(chan struct{})}
	go p.read()
	go func() {
		// 종료 상태는 보지 않는다. 신호로 끝내는 것이 정상 경로다.
		_ = cmd.Wait()
		close(p.exited)
	}()
	return p, nil
}

// read는 첫 줄을 넘기고 나머지를 버린다. 읽지 않으면 프로그램이 쓰다가 멈춘다.
func (p *process) read() {
	r := bufio.NewReaderSize(p.out, maxLine)
	line, err := r.ReadSlice('\n')
	if err != nil {
		p.first <- ""
	} else {
		p.first <- strings.TrimSuffix(string(line), "\n")
	}
	// stop이 pipe를 닫으면 오류로 끝난다.
	_, _ = io.Copy(io.Discard, r)
}

// address는 "listening <주소>" 첫 줄을 wait까지 기다린다. 주소는 loopback이어야 한다.
func (p *process) address(ctx context.Context, wait time.Duration) (string, error) {
	var line string
	select {
	case line = <-p.first:
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(wait):
		return "", fmt.Errorf("%s 안에 주소를 알리지 않음", wait)
	}
	addr, ok := strings.CutPrefix(line, "listening ")
	if !ok {
		return "", errors.New("첫 줄이 listening <주소>가 아님")
	}
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || !ap.Addr().IsLoopback() || ap.Addr().Zone() != "" || ap.Port() == 0 {
		return "", errors.New("주소가 loopback의 ip:port가 아님")
	}
	return net.JoinHostPort(ap.Addr().String(), strconv.Itoa(int(ap.Port()))), nil
}

func (p *process) ended() bool {
	select {
	case <-p.exited:
		return true
	default:
		return false
	}
}

// stop은 SIGTERM을 보내고 grace 뒤에도 남아 있으면 강제로 끝낸다.
func (p *process) stop(grace time.Duration) {
	if !p.ended() {
		if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
			log.Printf("signal target: %v", err)
		}
		select {
		case <-p.exited:
		case <-time.After(grace):
			if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				log.Printf("kill target: %v", err)
			}
			<-p.exited
		}
	}
	if err := errors.Join(p.out.Close(), os.RemoveAll(p.home)); err != nil {
		// 대상 프로그램이 HOME에 만든 파일 이름이 섞인다.
		log.Printf("clean up target: %s", neutral.Text(err.Error()))
	}
}
