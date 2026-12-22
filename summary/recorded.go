package summary

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
)

// Recorded는 파일에 녹화한 응답을 돌려주는 Model이다. 요청은 보지 않는다.
type Recorded struct{ Path string }

// Complete는 Path의 응답을 읽는다. JSON이 아니면 ErrResponse다.
func (m Recorded) Complete(context.Context, Request) (Response, error) {
	data, err := os.ReadFile(m.Path)
	if err != nil {
		return Response{}, err
	}
	var r Response
	if err := json.Unmarshal(data, &r); err != nil {
		return Response{}, fmt.Errorf("%w: %s: %w", ErrResponse, m.Path, err)
	}
	return r, nil
}
