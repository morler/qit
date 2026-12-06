package agent

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/paul-nameless/qit/internal/llm"
	"github.com/paul-nameless/qit/internal/strutil"
	"github.com/paul-nameless/qit/internal/tools"
)

const buildLogMinBytes = 3000

type requestReduction struct {
	logs map[buildLogKey]shownLog
	last time.Time
	ttl  time.Duration
}

type buildLogKey struct {
	id   string
	body [sha256.Size]byte
}

type shownLog struct {
	count   int
	path    string
	summary string
}

func buildLog(b llm.Block) bool {
	return b.Type == llm.BlockToolResult && b.BuildLog && !b.IsError && len(b.Images) == 0 &&
		len(b.Calls) == 1 && b.Calls[0].Tool == "bash" && b.Calls[0].OK &&
		len(b.Text) >= buildLogMinBytes && utf8.ValidString(b.Text) && strings.IndexByte(b.Text, 0) < 0
}

func logKey(b llm.Block) buildLogKey {
	return buildLogKey{id: b.ToolUseID, body: sha256.Sum256([]byte(b.Text))}
}

func (r *requestReduction) finish(original, sent []llm.Message, track bool, ttl time.Duration, now time.Time) {
	r.last, r.ttl = now, ttl
	if !track {
		return
	}
	next := make(map[buildLogKey]shownLog, len(r.logs))
	for i, m := range original {
		for j, b := range m.Blocks {
			if buildLog(b) {
				key := logKey(b)
				log := r.logs[key]
				if sent[i].Blocks[j].BuildLog {
					log.count = min(log.count+1, 2)
				}
				next[key] = log
			}
		}
	}
	r.logs = next
}

func (r *requestReduction) apply(msgs []llm.Message, dir func() string, d *llm.RequestUsage, ttl time.Duration, now time.Time) []llm.Message {
	cold := !r.last.IsZero() && now.Sub(r.last) >= max(r.ttl, ttl)
	var reduced []llm.Message
	for i, m := range msgs {
		var blocks []llm.Block
		for j, b := range m.Blocks {
			if !buildLog(b) {
				continue
			}
			key := logKey(b)
			log := r.logs[key]
			if log.count < 2 {
				continue
			}
			if log.path == "" {
				if !cold || d.Kind != requestTurn || d.Attempt > 1 {
					d.DeferredResults++
					continue
				}
				path, err := archiveLog(dir(), b.Text)
				if err != nil {
					d.ArchiveFailures++
					continue
				}
				log.path = path
				log.summary = summarizeLog(path, b.Text)
				r.logs[key] = log
			} else if !validArchive(log.path, len(b.Text), key.body) {
				log.path, log.summary = "", ""
				r.logs[key] = log
				d.ArchiveFailures++
				continue
			}
			if reduced == nil {
				reduced = slices.Clone(msgs)
			}
			if blocks == nil {
				blocks = slices.Clone(m.Blocks)
				reduced[i].Blocks = blocks
			}
			b.Text, b.BuildLog = log.summary, false
			blocks[j] = b
			d.ReducedResults++
		}
	}
	switch {
	case d.ReducedResults > 0:
		d.Reduction = "old_build_log"
	case d.ArchiveFailures > 0:
		d.Reduction = "archive_unavailable"
	case d.DeferredResults > 0:
		d.Reduction = "cache_deferred"
	default:
		d.Reduction = "no_eligible_log"
	}
	return reduced
}

func validArchive(path string, size int, hash [sha256.Size]byte) bool {
	if !tools.PrivateDir(filepath.Dir(path)) {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() != int64(size) {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && sha256.Sum256(data) == hash
}

func archiveLog(dir, text string) (string, error) {
	if dir == "" {
		return "", errors.New("no private session scratch directory")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
		return "", err
	}
	if !tools.PrivateDir(dir) {
		return "", fmt.Errorf("not a private directory: %s", dir)
	}
	f, err := os.CreateTemp(dir, "build-*.txt")
	if err != nil {
		return "", err
	}
	_, writeErr := io.WriteString(f, text)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(f.Name())
		if writeErr != nil {
			return "", writeErr
		}
		return "", closeErr
	}
	return f.Name(), nil
}

func summarizeLog(path, text string) string {
	return fmt.Sprintf("[Older successful Go test/build output, %d bytes. Full log: %q. Recover with read(path, {offset, limit}), using 1-based line ranges.]\n%s\n…\n%s", len(text), path, strutil.CutStart(text, 320), strutil.CutEnd(text, 320))
}
