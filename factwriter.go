package quadwire

import (
	"bytes"
	"encoding/json"
	"os"
	"sync"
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

type fileSink struct {
	affMu         sync.Mutex
	affDirty      bool
	affPath       string
	affMax        time.Duration
	affMaxEntries int
	affSticks     map[string]string

	callsMu  sync.Mutex
	callsQ   []callRow
	callsMax int
	callsT   time.Duration

	logMu  sync.Mutex
	logBuf []byte
	logMax int
	logT   time.Duration

	writeMu    sync.Mutex
	callsPathF string
	logPathF   string

	flushCh   chan struct{}
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func newFileSink(dir string) *fileSink {
	fw := &fileSink{
		affPath:       dir + "/affinity.json",
		affMax:        90 * time.Second,
		affMaxEntries: 10000,
		affSticks:     map[string]string{},
		callsMax:      512,
		callsT:        180 * time.Second,
		logMax:        1 << 20,
		logT:          10 * time.Minute,
		callsPathF:    dir + "/calls.ndjson",
		logPathF:      dir + "/log-v1.bin",
		flushCh:       make(chan struct{}, 1),
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
	}
	go fw.run()
	return fw
}

func newFactWriter(dir string) *fileSink { return newFileSink(dir) }

// Record enqueues one request's row without blocking on disk I/O.
func (fw *fileSink) Record(rec Record) {
	row := callRow{RequestID: rec.ID, Model: rec.Model, Served: rec.Provider, At: rec.At}
	if rec.Usage.Counted || rec.Usage.Prompt > 0 || rec.Usage.Completion > 0 {
		row.Usage, _ = json.Marshal(rec.Usage)
	}
	fw.callsMu.Lock()
	if len(fw.callsQ) < fw.callsMax*4 {
		fw.callsQ = append(fw.callsQ, row)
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
	b, _ := json.Marshal(fw.affSticks)
	fw.affDirty = false
	fw.affMu.Unlock()

	fw.writeMu.Lock()
	writeFile(fw.affPath, b)
	fw.writeMu.Unlock()
}

func (fw *fileSink) flushCalls() {
	fw.callsMu.Lock()
	batch := fw.callsQ
	fw.callsQ = nil
	fw.callsMu.Unlock()
	if len(batch) == 0 {
		return
	}
	var buf bytes.Buffer
	for _, row := range batch {
		b, err := json.Marshal(row)
		if err != nil {
			continue
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if buf.Len() == 0 {
		return
	}
	fw.writeMu.Lock()
	appendFile(fw.callsPathF, buf.Bytes())
	fw.writeMu.Unlock()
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
