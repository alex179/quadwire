package quadwire

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

// The fact writer: one goroutine, three rhythms, as observed by a 1s-
// resolution watch over ~/.config/magpie (2026-12-23, 8 change moments in
// 10 minutes):
//
//	affinity.json     write-behind, coalesced: sticks change -> saveSticks()
//	                (affinity.go:282/319), observed <90s bursts
//	calls-v15        ~180s batch (02:44:37 -> 02:47:37, both on :37)
//	log-v1.bin       inner ring: >10min without moving in the window
//
// And the crash window (kill -9 mid-stream, 2026-12-23): client exit 52,
// 0 bytes; pre/mid/post snapshots identical; the upstream had begun
// generating. Nothing on disk recorded the request — the in-memory tail
// died with the process. magpie tolerates this because a human reads the
// ledger; a gateway with gates reads it with a mutex.

type callRow struct {
	RequestID string
	Model     string
	Served    string
	Usage     json.RawMessage
	At        time.Time
}

type fileSink struct {
	// affinity: dirty flag + max-wait; a burst coalesces into one write
	affMu     sync.Mutex
	affDirty  bool
	affPath   string
	affMax    time.Duration
	affSticks map[string]string

	// calls: batched on a ticker
	callsMu  sync.Mutex
	callsQ   []callRow
	callsMax int
	callsT   time.Duration

	// log: inner ring, flushed on size or long idle
	logMu  sync.Mutex
	logBuf []byte
	logMax int
	logT   time.Duration

	callsPathF string
	logPathF   string
}

// newFileSink is the default FactSink: rows queue, three tickers drain.
func newFileSink(dir string) *fileSink {
	fw := &fileSink{
		affPath: dir + "/affinity.json", affMax: 90 * time.Second,
		affSticks: map[string]string{},
		callsMax:  512, callsT: 180 * time.Second,
		logMax: 1 << 20, logT: 10 * time.Minute,
		callsPathF: dir + "/calls-v15.json",
		logPathF:   dir + "/log-v1.bin",
	}
	go fw.run()
	return fw
}

// newFactWriter is the test-side name.
func newFactWriter(dir string) *fileSink { return newFileSink(dir) }

// Record is the FactSink surface: one request's row.
func (fw *fileSink) Record(rec Record) {
	row := callRow{RequestID: rec.ID, Model: rec.Model, Served: rec.Provider, At: rec.At}
	if rec.Usage.Counted || rec.Usage.Prompt > 0 || rec.Usage.Completion > 0 {
		row.Usage, _ = json.Marshal(rec.Usage)
	}
	fw.callsMu.Lock()
	if len(fw.callsQ) < fw.callsMax {
		fw.callsQ = append(fw.callsQ, row)
	}
	full := len(fw.callsQ) >= fw.callsMax
	fw.callsMu.Unlock()
	if full {
		fw.flushCalls()
	}
}

func (fw *fileSink) run() {
	affTick := time.NewTicker(fw.affMax)
	defer affTick.Stop()
	callTick := time.NewTicker(fw.callsT)
	defer callTick.Stop()
	logTick := time.NewTicker(fw.logT)
	defer logTick.Stop()
	for {
		select {
		case <-affTick.C:
			fw.flushAffinity()
		case <-callTick.C:
			fw.flushCalls()
		case <-logTick.C:
			fw.flushLog()
		}
	}
}

// stick records who answered a conversation: the prompt-cache stick.
func (fw *fileSink) stick(conv, provider string) {
	fw.affMu.Lock()
	fw.affSticks[conv] = provider
	fw.affDirty = true
	fw.affMu.Unlock()
}

func (fw *fileSink) flushAffinity() {
	fw.affMu.Lock()
	if !fw.affDirty {
		fw.affMu.Unlock()
		return
	}
	b, _ := json.Marshal(fw.affSticks)
	fw.affDirty = false
	fw.affMu.Unlock()
	writeFile(fw.affPath, b)
}

func (fw *fileSink) flushCalls() {
	fw.callsMu.Lock()
	batch := fw.callsQ
	fw.callsQ = nil
	fw.callsMu.Unlock()
	if len(batch) == 0 {
		return
	}
	b, _ := json.Marshal(batch)
	appendFile(fw.callsPathF, b)
}

func (fw *fileSink) logLine(line []byte) {
	fw.logMu.Lock()
	fw.logBuf = append(fw.logBuf, line...)
	fw.logBuf = append(fw.logBuf, '\n')
	full := len(fw.logBuf) >= fw.logMax
	fw.logMu.Unlock()
	if full {
		fw.flushLog()
	}
}

func (fw *fileSink) flushLog() {
	fw.logMu.Lock()
	b := fw.logBuf
	fw.logBuf = nil
	fw.logMu.Unlock()
	if len(b) == 0 {
		return
	}
	appendFile(fw.logPathF, b)
}

func writeFile(path string, b []byte) {
	_ = os.WriteFile(path, b, 0o600) // magpie: JSON, whole-file rewrite
}

func appendFile(path string, b []byte) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(b)
}
