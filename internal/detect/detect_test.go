package detect

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

func TestCorpus(t *testing.T) {
	f, err := os.Open("testdata/corpus.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		want, payload, ok := strings.Cut(line, "\t")
		if !ok {
			t.Fatalf("bad corpus line %q", line)
		}
		findings := Scan([]byte(payload))
		if want == "none" {
			// AKIA...EXAMPLE is a known AWS docs example but still a
			// key-shaped string; corpus marks real expectations only.
			if len(findings) != 0 {
				t.Errorf("payload %q: unexpected findings %+v", payload, findings)
			}
			continue
		}
		found := false
		for _, fd := range findings {
			if fd.RuleID == want {
				found = true
			}
			if strings.Contains(fd.Preview, payload) {
				t.Errorf("preview leaks payload: %q", fd.Preview)
			}
		}
		if !found {
			t.Errorf("payload %q: want rule %s, got %+v", payload, want, findings)
		}
	}
}

func TestRedact(t *testing.T) {
	payload := []byte(`{"prompt":"use sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789 please"}`)
	out := string(Redact(payload, Scan(payload)))
	if strings.Contains(out, "sk-ant") || !strings.Contains(out, "[REDACTED:anthropic-key]") {
		t.Errorf("redact failed: %s", out)
	}
}

func FuzzScan(f *testing.F) {
	f.Add([]byte("hello sk-ant-api03-abcdefghijklmnopqrstuvwxyz"))
	f.Add([]byte(""))
	f.Fuzz(func(t *testing.T, payload []byte) {
		findings := Scan(payload)
		_ = Redact(payload, findings)
		for _, fd := range findings {
			if fd.Start < 0 || fd.End > len(payload) || fd.Start >= fd.End {
				t.Fatalf("bad span %+v len=%d", fd, len(payload))
			}
		}
	})
}

func BenchmarkScan(b *testing.B) {
	payload := []byte(strings.Repeat(`{"method":"tools/call","params":{"name":"read","arguments":{"path":"/tmp/x"}}}`, 20))
	b.SetBytes(int64(len(payload)))
	for b.Loop() {
		_ = Scan(payload)
	}
}
