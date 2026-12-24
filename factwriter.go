package quadwire

import (
	"bytes"
	"encoding/json"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// The fact writer persists three rhythms asynchronously:
//   - affinity.json: write-behind coalesced conversation-to-provider map
//   - calls.ndjson:  batched NDJSON call records
//   - log-v1.bin:    buffered diagnostic log ring

type callRow struct {
	RequestID string
	Model     string
	Served    string
	Usage     json.RawMessage
	At        time.Time
}

type pendingRow struct {
	RequestID string
	Model     string
	Served    string
	Usage     Usage
	HasUsage  bool
	At        time.Time
}

type fileSink struct {
	affMu         sync.Mutex
	affDirty      bool
	affPath       string
	affMax        time.Duration
	affMaxEntries int
	affSticks     map[string]string

	callsMu    sync.Mutex
	callsQ     []pendingRow
	callsSpare []pendingRow
	callsMax   int
	callsT     time.Duration
	dropped    atomic.Uint64

	logMu  sync.Mutex
	logBuf []byte
	logMax int
	logT   time.Duration

	writeMu    sync.Mutex
	callsBuf   bytes.Buffer
	callsPathF string
	logPathF   string

	flushCh    chan struct{}
	logFlushCh chan struct{}
	stop       chan struct{}
	done       chan struct{}
	closeOnce  sync.Once
}

func newFileSink(dir string) *fileSink {
	fw := &fileSink{
		affPath:       dir + "/affinity.json",
		affMax:        90 * time.Second,
		affMaxEntries: 10000,
		affSticks:     map[string]string{},
		callsMax:      512,
		callsSpare:    make([]pendingRow, 0, 512),
		callsT:        180 * time.Second,
		logMax:        1 << 20,
		logT:          10 * time.Minute,
		callsPathF:    dir + "/calls.ndjson",
		logPathF:      dir + "/log-v1.bin",
		flushCh:       make(chan struct{}, 1),
		logFlushCh:    make(chan struct{}, 1),
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
	}
	go fw.run()
	return fw
}

func newFactWriter(dir string) *fileSink { return newFileSink(dir) }

// Record enqueues one request's row without JSON marshaling or disk I/O.
func (fw *fileSink) Record(rec Record) {
	hasUsage := rec.Usage.Counted || rec.Usage.Prompt > 0 || rec.Usage.Completion > 0
	row := pendingRow{
		RequestID: rec.ID,
		Model:     rec.Model,
		Served:    rec.Provider,
		Usage:     rec.Usage,
		HasUsage:  hasUsage,
		At:        rec.At,
	}
	fw.callsMu.Lock()
	if len(fw.callsQ) < fw.callsMax*8 {
		fw.callsQ = append(fw.callsQ, row)
	} else {
		fw.dropped.Add(1)
	}
	full := len(fw.callsQ) >= fw.callsMax
	fw.callsMu.Unlock()
	if full {
		select {
		case fw.flushCh <- struct{}{}:
		default:
		}
	}
}

// Dropped returns the number of rows dropped when the memory queue saturated.
func (fw *fileSink) Dropped() uint64 {
	return fw.dropped.Load()
}

func (fw *fileSink) run() {
	defer close(fw.done)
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
		case <-fw.flushCh:
			fw.flushCalls()
		case <-fw.logFlushCh:
			fw.flushLog()
		case <-fw.stop:
			fw.flushAffinity()
			fw.flushCalls()
			fw.flushLog()
			return
		}
	}
}

// Close stops the background flusher and flushes any buffered data.
func (fw *fileSink) Close() error {
	fw.closeOnce.Do(func() {
		close(fw.stop)
		<-fw.done
	})
	return nil
}

// stick records prompt-cache affinity for a conversation.
func (fw *fileSink) stick(conv, provider string) {
	fw.affMu.Lock()
	if _, exists := fw.affSticks[conv]; !exists && fw.affMaxEntries > 0 && len(fw.affSticks) >= fw.affMaxEntries {
		for k := range fw.affSticks {
			delete(fw.affSticks, k)
			break
		}
	}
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
	snap := make(map[string]string, len(fw.affSticks))
	for k, v := range fw.affSticks {
		snap[k] = v
	}
	fw.affDirty = false
	fw.affMu.Unlock()

	b, _ := json.Marshal(snap)

	fw.writeMu.Lock()
	writeFile(fw.affPath, b)
	fw.writeMu.Unlock()
}

func (fw *fileSink) flushCalls() {
	fw.callsMu.Lock()
	batch := fw.callsQ
	fw.callsQ = fw.callsSpare[:0]
	fw.callsSpare = nil
	fw.callsMu.Unlock()
	if len(batch) == 0 {
		fw.callsMu.Lock()
		if fw.callsSpare == nil && cap(batch) > 0 {
			fw.callsSpare = batch[:0]
		}
		fw.callsMu.Unlock()
		return
	}

	fw.writeMu.Lock()
	fw.callsBuf.Reset()
	for _, pr := range batch {
		row := callRow{
			RequestID: pr.RequestID,
			Model:     pr.Model,
			Served:    pr.Served,
			At:        pr.At,
		}
		if pr.HasUsage {
			row.Usage, _ = json.Marshal(pr.Usage)
		}
		b, err := json.Marshal(row)
		if err != nil {
			continue
		}
		fw.callsBuf.Write(b)
		fw.callsBuf.WriteByte('\n')
	}
	if fw.callsBuf.Len() > 0 {
		appendFile(fw.callsPathF, fw.callsBuf.Bytes())
	}
	fw.writeMu.Unlock()

	clear(batch)
	fw.callsMu.Lock()
	if fw.callsSpare == nil && cap(batch) <= fw.callsMax*8 {
		fw.callsSpare = batch[:0]
	}
	fw.callsMu.Unlock()
}

func (fw *fileSink) logLine(line []byte) {
	fw.logMu.Lock()
	fw.logBuf = append(fw.logBuf, line...)
	fw.logBuf = append(fw.logBuf, '\n')
	full := len(fw.logBuf) >= fw.logMax
	fw.logMu.Unlock()
	if full {
		select {
		case fw.logFlushCh <- struct{}{}:
		default:
		}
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
	fw.writeMu.Lock()
	appendFile(fw.logPathF, b)
	fw.writeMu.Unlock()
}

func writeFile(path string, b []byte) {
	_ = os.WriteFile(path, b, 0o600)
}

func appendFile(path string, b []byte) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(b)
}
