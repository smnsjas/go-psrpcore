package outofproc

import (
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/google/uuid"
)

func BenchmarkParsePacket(b *testing.B) {
	guid := uuid.New()
	data := base64.StdEncoding.EncodeToString(make([]byte, 32*1024))
	line := fmt.Sprintf("<Data Stream='Default' PSGuid='%s'>%s", guid, data)

	for _, tc := range []struct {
		name, input string
		valid       bool
	}{
		{"valid", line + "</Data>", true},
		{"missingEnd", line, false},
	} {
		for _, parser := range []struct {
			name string
			fast bool
		}{{"validatedBase64", true}, {"xmlTokens", false}} {
			b.Run(tc.name+"/"+parser.name, func(b *testing.B) {
				input := []byte(tc.input)
				b.SetBytes(int64(len(input)))
				b.ReportAllocs()
				for b.Loop() {
					_, err := parsePacket(input, parser.fast)
					if (err == nil) != tc.valid {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkSendData(b *testing.B) {
	// benchmark the payload construction part primarily
	// We use a discard writer to avoid IO noise
	t := &Transport{
		writer: &discardWriter{},
	}
	guid := uuid.New()
	data := make([]byte, 1024) // 1KB payload

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := t.SendData(guid, data); err != nil {
			b.Fatalf("SendData failed: %v", err)
		}
	}
}

type discardWriter struct{}

func (w *discardWriter) Write(p []byte) (int, error) {
	return len(p), nil
}
