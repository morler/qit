package orchestration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
)

func TestPairedMatrixDryLog(t *testing.T) {
	t.Parallel()
	var log, plan bytes.Buffer
	if err := WritePairedPlan(&plan, "."); err != nil {
		t.Fatal(err)
	}
	if err := WritePairedMatrixDry(t.Context(), &log, "."); err != nil {
		t.Fatal(err)
	}
	data := log.Bytes()
	digest := fmt.Appendf(nil, "%x", sha256.Sum256(plan.Bytes()))
	if !bytes.Contains(data, digest) || bytes.Count(data, []byte(`"status":"simulated"`)) != 216 || bytes.Count(data, []byte{'\n'}) != 434 {
		t.Fatal("matrix log does not match the frozen plan")
	}
	if err := CheckPairedMatrixDry(bytes.NewReader(data), "."); err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(data, []byte{'\n'})
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"completion missing", bytes.Join(lines[:433], nil)},
		{"truncated final newline", data[:len(data)-1]},
		{"trailing record", bytes.Join([][]byte{data, lines[433]}, nil)},
		{"wrong order", bytes.Join(append([][]byte{lines[0], lines[2], lines[1]}, lines[3:]...), nil)},
		{"wrong mode", bytes.Replace(data, []byte("paired-matrix-dry"), []byte("formal"), 1)},
		{"wrong sample", bytes.Replace(data, []byte("paired-v1-seq-echo-then-mark-r0-A"), []byte("pilot-dry-batch-r0-A"), 1)},
		{"wrong digest", bytes.Replace(data, digest, []byte("wrong"), 1)},
		{"wrong status", bytes.Replace(data, []byte("simulated"), []byte("success"), 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := CheckPairedMatrixDry(bytes.NewReader(tc.data), "."); err == nil {
				t.Fatal("accepted an invalid matrix log")
			}
		})
	}
}

func TestPairedMatrixDryCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out bytes.Buffer
	w := cancelAfterWrite{&out, cancel}
	if err := WritePairedMatrixDry(ctx, w, "."); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if bytes.Count(out.Bytes(), []byte{'\n'}) != 1 || CheckPairedMatrixDry(&out, ".") == nil {
		t.Fatal("cancellation did not leave exactly one header and no completion")
	}
}

type cancelAfterWrite struct {
	out    *bytes.Buffer
	cancel context.CancelFunc
}

func (w cancelAfterWrite) Write(data []byte) (int, error) {
	w.cancel()
	return w.out.Write(data)
}
