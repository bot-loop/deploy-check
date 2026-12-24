package demo

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bot-loop/deploy-check/internal/neutral"
)

// LogKind는 데모 서비스가 쓰는 로그의 종류다.
type LogKind string

const (
	logItemsListed   LogKind = "items_listed"
	logItemViewed    LogKind = "item_viewed"
	logItemNotFound  LogKind = "item_not_found"
	logOrderCreated  LogKind = "order_created"
	logOrderRejected LogKind = "order_rejected"
)

// LogKinds는 모든 종류를 고정된 순서로 돌려준다.
func LogKinds() []LogKind {
	return []LogKind{logItemsListed, logItemViewed, logItemNotFound, logOrderCreated, logOrderRejected}
}

// ParseLogKind는 이름을 LogKind로 바꾼다. 빈 이름은 빈 값이고 모르는 이름은 오류다.
func ParseLogKind(name string) (LogKind, error) {
	kind := LogKind(name)
	if name == "" || slices.Contains(LogKinds(), kind) {
		return kind, nil
	}
	names := make([]string, len(LogKinds()))
	for i, k := range LogKinds() {
		names[i] = string(k)
	}
	return "", fmt.Errorf("unknown log kind %q (available: %s)", name, strings.Join(names, ", "))
}

// logger는 JSON Lines를 쓴다. w가 nil이면 쓰지 않는다.
type logger struct {
	mu      sync.Mutex // 요청마다 다른 고루틴이 쓴다
	w       io.Writer
	version string
	drop    LogKind // 쓰지 않을 종류
}

func (l *logger) write(kind LogKind) {
	if l.w == nil || kind == l.drop {
		return
	}
	line := struct {
		Time    string  `json:"time"`
		Event   LogKind `json:"event"`
		Version string  `json:"version"`
	}{time.Now().UTC().Format(timeLayout), kind, l.version}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := json.NewEncoder(l.w).Encode(line); err != nil {
		// 로그 파일의 경로가 섞인다.
		log.Printf("write event log: %s", neutral.Text(err.Error()))
	}
}
