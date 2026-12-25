package quadwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
)

func jsonSkipWS(b []byte, i int) int {
	for i < len(b) && isJSONSpace(b[i]) {
		i++
	}
	return i
}

func jsonTrimWS(b []byte) []byte {
	i, j := 0, len(b)
	for i < j && isJSONSpace(b[i]) {
		i++
	}
	for j > i && isJSONSpace(b[j-1]) {
		j--
	}
	return b[i:j]
}

func jsonNullTrim(v []byte) []byte {
	t := jsonTrimWS(v)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return nil
	}
	return t
}

func jsonScanString(b []byte, i int) (raw []byte, hasEsc bool, next int, ok bool) {
	n := len(b)
	if i >= n || b[i] != '"' {
		return nil, false, i, false
	}
	i++
	start := i
	for i < n {
		c := b[i]
		if c == '"' {
			return b[start:i], hasEsc, i + 1, true
		}
		if c == '\\' {
			hasEsc = true
			if i+1 >= n {
				return nil, false, i, false
			}
			i += 2
			continue
		}
		if c < 0x20 {
			return nil, false, i, false
		}
		i++
	}
	return nil, false, i, false
}

// jsonScanStringLiteral validates a JSON string token and returns the quoted
// JSON slice (e.g. `"hello"`) without allocation. nonEmpty is true when len(lit) > 2.
func jsonScanStringLiteral(val []byte) (lit []byte, nonEmpty bool) {
	val = jsonNullTrim(val)
	if len(val) < 2 || val[0] != '"' {
		return nil, false
	}
	_, _, next, ok := jsonScanString(val, 0)
	if !ok || next != len(val) {
		return nil, false
	}
	return val, len(val) > 2
}

// jsonDecodeStringInto unescapes a quoted JSON string literal into dst.
func jsonDecodeStringInto(dst, val []byte) ([]byte, bool) {
	val = jsonNullTrim(val)
	if len(val) == 0 {
		return dst, false
	}
	raw, hasEsc, next, ok := jsonScanString(val, 0)
	if !ok || next != len(val) {
		return dst, false
	}
	if !hasEsc {
		return append(dst, raw...), true
	}
	if bytes.Index(raw, []byte(`\u`)) >= 0 {
		var s string
		if json.Unmarshal(val, &s) != nil {
			return dst, false
		}
		return append(dst, s...), true
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			dst = append(dst, raw[i])
			continue
		}
		i++
		if i >= len(raw) {
			return dst, false
		}
		switch raw[i] {
		case '"', '\\', '/':
			dst = append(dst, raw[i])
		case 'b':
			dst = append(dst, '\b')
		case 'f':
			dst = append(dst, '\f')
		case 'n':
			dst = append(dst, '\n')
		case 'r':
			dst = append(dst, '\r')
		case 't':
			dst = append(dst, '\t')
		default:
			var s string
			if json.Unmarshal(val, &s) != nil {
				return dst, false
			}
			return append(dst, s...), true
		}
	}
	return dst, true
}

func jsonDecodeString(val []byte) (string, bool) {
	val = jsonNullTrim(val)
	if len(val) == 0 {
		return "", false
	}
	raw, hasEsc, next, ok := jsonScanString(val, 0)
	if !ok || next != len(val) {
		return "", false
	}
	if !hasEsc {
		return string(raw), true
	}
	var stack [256]byte
	out, ok := jsonDecodeStringInto(stack[:0], val)
	if !ok {
		return "", false
	}
	return string(out), true
}

func jsonParseFloat(val []byte) (float64, bool) {
	val = jsonNullTrim(val)
	if len(val) == 0 {
		return 0, false
	}
	f, err := strconv.ParseFloat(string(val), 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

func jsonCopyRaw(v []byte) json.RawMessage {
	t := jsonNullTrim(v)
	if len(t) == 0 {
		return nil
	}
	cp := make([]byte, len(t))
	copy(cp, t)
	return cp
}

// jsonCur is a zero-closure single-pass JSON pull parser.
type jsonCur struct {
	b       []byte
	i       int
	kbuf    [64]byte
	scratch []byte
	err     bool
}

func (c *jsonCur) skipWS() { c.i = jsonSkipWS(c.b, c.i) }

func (c *jsonCur) peek() byte {
	c.skipWS()
	if c.i >= len(c.b) {
		return 0
	}
	return c.b[c.i]
}

func (c *jsonCur) consumeNull() bool {
	c.skipWS()
	if c.i+4 <= len(c.b) && string(c.b[c.i:c.i+4]) == "null" {
		c.i += 4
		return true
	}
	return false
}

func (c *jsonCur) enterObj() (first, empty, ok bool) {
	if c.err {
		return false, false, false
	}
	c.skipWS()
	if c.i >= len(c.b) || c.b[c.i] != '{' {
		c.err = true
		return false, false, false
	}
	c.i = jsonSkipWS(c.b, c.i+1)
	if c.i < len(c.b) && c.b[c.i] == '}' {
		c.i++
		return false, true, true
	}
	return true, false, true
}

func (c *jsonCur) nextKey(first *bool) (key []byte, done, ok bool) {
	if c.err {
		return nil, false, false
	}
	if *first {
		*first = false
	} else {
		c.skipWS()
		if c.i >= len(c.b) {
			c.err = true
			return nil, false, false
		}
		if c.b[c.i] == '}' {
			c.i++
			return nil, true, true
		}
		if c.b[c.i] != ',' {
			c.err = true
			return nil, false, false
		}
		c.i = jsonSkipWS(c.b, c.i+1)
	}
	rawKey, hasEsc, next, sok := jsonScanString(c.b, c.i)
	if !sok {
		c.err = true
		return nil, false, false
	}
	if !hasEsc {
		key = rawKey
	} else {
		dec, dok := jsonDecodeStringInto(c.kbuf[:0], c.b[c.i:next])
		if !dok {
			c.err = true
			return nil, false, false
		}
		key = dec
	}
	c.i = jsonSkipWS(c.b, next)
	if c.i >= len(c.b) || c.b[c.i] != ':' {
		c.err = true
		return nil, false, false
	}
	c.i = jsonSkipWS(c.b, c.i+1)
	return key, false, true
}

func (c *jsonCur) key(first *bool) ([]byte, bool) {
	k, done, ok := c.nextKey(first)
	if !ok || done {
		return nil, false
	}
	return k, true
}

func (c *jsonCur) enterArr() (first, empty, ok bool) {
	if c.err {
		return false, false, false
	}
	c.skipWS()
	if c.i >= len(c.b) || c.b[c.i] != '[' {
		c.err = true
		return false, false, false
	}
	c.i = jsonSkipWS(c.b, c.i+1)
	if c.i < len(c.b) && c.b[c.i] == ']' {
		c.i++
		return false, true, true
	}
	return true, false, true
}

func (c *jsonCur) nextElem(first *bool) (done, ok bool) {
	if c.err {
		return false, false
	}
	if *first {
		*first = false
		c.skipWS()
		if c.i >= len(c.b) {
			c.err = true
			return false, false
		}
		return false, true
	}
	c.skipWS()
	if c.i >= len(c.b) {
		c.err = true
		return false, false
	}
	if c.b[c.i] == ']' {
		c.i++
		return true, true
	}
	if c.b[c.i] != ',' {
		c.err = true
		return false, false
	}
	c.i = jsonSkipWS(c.b, c.i+1)
	if c.i >= len(c.b) {
		c.err = true
		return false, false
	}
	return false, true
}

func (c *jsonCur) elem(first *bool) bool {
	done, ok := c.nextElem(first)
	return ok && !done
}

func (c *jsonCur) readScalar() ([]byte, bool) {
	c.skipWS()
	start := c.i
	for c.i < len(c.b) && c.b[c.i] != ',' && c.b[c.i] != '}' && c.b[c.i] != ']' && !isJSONSpace(c.b[c.i]) {
		c.i++
	}
	return c.b[start:c.i], c.i > start
}

func (c *jsonCur) readValueSlice() ([]byte, bool) {
	vs, ve, ok := jsonScanValue(c.b, c.i)
	if !ok {
		return nil, false
	}
	c.i = ve
	return c.b[vs:ve], true
}

func (c *jsonCur) skipVal() bool {
	_, ve, ok := jsonScanValue(c.b, c.i)
	if !ok {
		return false
	}
	c.i = ve
	return true
}

func (c *jsonCur) readStr() (string, bool) {
	if c.consumeNull() {
		return "", false
	}
	c.skipWS()
	raw, hasEsc, next, ok := jsonScanString(c.b, c.i)
	if !ok {
		return "", false
	}
	if !hasEsc {
		c.i = next
		return string(raw), true
	}
	dec, dok := jsonDecodeStringInto(c.scratch[:0], c.b[c.i:next])
	c.scratch = dec[:0]
	c.i = next
	if !dok {
		return "", false
	}
	return string(dec), true
}

func (c *jsonCur) readOptStr() (string, bool) {
	if c.consumeNull() {
		return "", true
	}
	if c.peek() == '"' {
		return c.readStr()
	}
	return "", c.skipVal()
}

func (c *jsonCur) readInt() (int, bool) {
	if c.consumeNull() {
		return 0, false
	}
	if pk := c.peek(); pk == '"' || pk == '{' || pk == '[' {
		c.skipVal()
		return 0, false
	}
	v, ok := c.readScalar()
	if !ok {
		return 0, false
	}
	return jsonParseInt(v)
}

func (c *jsonCur) readIntPtr() *int {
	if n, ok := c.readInt(); ok {
		return &n
	}
	return nil
}

func (c *jsonCur) readFloat() (float64, bool) {
	if c.consumeNull() {
		return 0, false
	}
	if pk := c.peek(); pk == '"' || pk == '{' || pk == '[' {
		c.skipVal()
		return 0, false
	}
	v, ok := c.readScalar()
	if !ok {
		return 0, false
	}
	return jsonParseFloat(v)
}

func (c *jsonCur) readFloatPtr() *float64 {
	if f, ok := c.readFloat(); ok {
		return &f
	}
	return nil
}

func (c *jsonCur) readBool() (bool, bool) {
	if c.consumeNull() {
		return false, false
	}
	if pk := c.peek(); pk == '"' || pk == '{' || pk == '[' {
		c.skipVal()
		return false, false
	}
	v, ok := c.readScalar()
	if !ok {
		return false, false
	}
	return jsonParseBool(v)
}

func (c *jsonCur) readBoolPtr() *bool {
	if b, ok := c.readBool(); ok {
		return &b
	}
	return nil
}

func (c *jsonCur) readStrArr() ([]string, bool) {
	if c.consumeNull() {
		return nil, true
	}
	first, empty, ok := c.enterArr()
	if !ok {
		return nil, false
	}
	if empty {
		return nil, true
	}
	var out []string
	for {
		done, nok := c.nextElem(&first)
		if !nok {
			return nil, false
		}
		if done {
			return out, true
		}
		s, sok := c.readStr()
		if !sok {
			return nil, false
		}
		out = append(out, s)
	}
}

func (c *jsonCur) readCopyRaw() (json.RawMessage, bool) {
	v, ok := c.readValueSlice()
	if !ok {
		return nil, false
	}
	return jsonCopyRaw(v), true
}

func (c *jsonCur) eof() bool {
	if c.err {
		return false
	}
	c.skipWS()
	return c.i == len(c.b)
}

func (c *jsonCur) s() string {
	v, ok := c.readOptStr()
	if !ok {
		c.err = true
	}
	return v
}

func (c *jsonCur) raw() json.RawMessage {
	v, ok := c.readCopyRaw()
	if !ok {
		c.err = true
	}
	return v
}

func (c *jsonCur) strArr() []string {
	v, ok := c.readStrArr()
	if !ok {
		c.err = true
	}
	return v
}

func (c *jsonCur) valSlice() []byte {
	v, ok := c.readValueSlice()
	if !ok {
		c.err = true
	}
	return v
}

func (c *jsonCur) skip() {
	if !c.skipVal() {
		c.err = true
	}
}

func jsonRawString(val []byte) ([]byte, bool) {
	val = jsonTrimWS(val)
	if len(val) < 2 || val[0] != '"' {
		return nil, false
	}
	raw, hasEsc, next, ok := jsonScanString(val, 0)
	if !ok || next != len(val) || hasEsc {
		return nil, false
	}
	return raw, true
}

func jsonScanValue(b []byte, i int) (start, end int, ok bool) {
	i = jsonSkipWS(b, i)
	n := len(b)
	if i >= n {
		return 0, 0, false
	}
	start = i
	switch b[i] {
	case '"':
		_, _, next, sok := jsonScanString(b, i)
		return start, next, sok
	case '{', '[':
		depth := 0
		for i < n {
			switch b[i] {
			case '"':
				_, _, next, sok := jsonScanString(b, i)
				if !sok {
					return 0, 0, false
				}
				i = next
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return start, i + 1, true
				}
			}
			i++
		}
		return 0, 0, false
	default:
		for i < n && b[i] != ',' && b[i] != '}' && b[i] != ']' && !isJSONSpace(b[i]) {
			i++
		}
		return start, i, i > start
	}
}

func jsonParseInt(val []byte) (int, bool) {
	val = jsonTrimWS(val)
	if len(val) == 0 {
		return 0, false
	}
	neg := val[0] == '-'
	i := 0
	if neg || val[0] == '+' {
		i = 1
	}
	if i >= len(val) {
		return 0, false
	}
	v := 0
	for ; i < len(val); i++ {
		if val[i] < '0' || val[i] > '9' {
			return 0, false
		}
		v = v*10 + int(val[i]-'0')
	}
	if neg {
		v = -v
	}
	return v, true
}

func jsonParseBool(val []byte) (bool, bool) {
	val = jsonTrimWS(val)
	return bytes.Equal(val, []byte("true")), bytes.Equal(val, []byte("true")) || bytes.Equal(val, []byte("false"))
}

func jsonForEachField(obj []byte, fn func(key, val []byte) bool) bool {
	n := len(obj)
	i := jsonSkipWS(obj, 0)
	if i >= n || obj[i] != '{' {
		return false
	}
	i = jsonSkipWS(obj, i+1)
	if i < n && obj[i] == '}' {
		return jsonSkipWS(obj, i+1) == n
	}
	for i < n {
		rawKey, hasEsc, next, ok := jsonScanString(obj, i)
		if !ok {
			return false
		}
		keyBytes := rawKey
		if hasEsc {
			dec, dok := jsonDecodeString(obj[i:next])
			if !dok {
				return false
			}
			keyBytes = []byte(dec)
		}
		i = jsonSkipWS(obj, next)
		if i >= n || obj[i] != ':' {
			return false
		}
		vs, ve, vok := jsonScanValue(obj, i+1)
		if !vok {
			return false
		}
		if fn != nil && !fn(keyBytes, obj[vs:ve]) {
			return true
		}
		i = jsonSkipWS(obj, ve)
		if i >= n {
			return false
		}
		if obj[i] == '}' {
			return jsonSkipWS(obj, i+1) == n
		}
		if obj[i] != ',' {
			return false
		}
		i = jsonSkipWS(obj, i+1)
	}
	return false
}

func jsonForEachElem(arr []byte, fn func(val []byte) bool) bool {
	n := len(arr)
	i := jsonSkipWS(arr, 0)
	if i >= n || arr[i] != '[' {
		return false
	}
	i = jsonSkipWS(arr, i+1)
	if i < n && arr[i] == ']' {
		return jsonSkipWS(arr, i+1) == n
	}
	for i < n {
		vs, ve, vok := jsonScanValue(arr, i)
		if !vok {
			return false
		}
		if fn != nil && !fn(arr[vs:ve]) {
			return true
		}
		i = jsonSkipWS(arr, ve)
		if i >= n {
			return false
		}
		if arr[i] == ']' {
			return jsonSkipWS(arr, i+1) == n
		}
		if arr[i] != ',' {
			return false
		}
		i = jsonSkipWS(arr, i+1)
	}
	return false
}

func jsonGetRaw(obj []byte, key string) (out []byte) {
	_ = jsonForEachField(obj, func(k, v []byte) bool {
		if string(k) == key {
			out = jsonNullTrim(v)
			return false
		}
		return true
	})
	return out
}

func jsonGetStr(obj []byte, key string) string {
	if raw := jsonGetRaw(obj, key); len(raw) > 0 {
		s, _ := jsonDecodeString(raw)
		return s
	}
	return ""
}

func jsonGetRawStr(obj []byte, key string) []byte {
	if raw := jsonGetRaw(obj, key); len(raw) > 0 {
		s, _ := jsonRawString(raw)
		return s
	}
	return nil
}

// jb is a zero-reflection stack-value JSON byte builder.
type jb struct {
	b   []byte
	err error
}

func newJB(capHint int) jb { return jb{b: make([]byte, 0, capHint)} }

func (j *jb) objComma() {
	if len(j.b) > 0 && j.b[len(j.b)-1] != '{' {
		j.b = append(j.b, ',')
	}
}

func (j *jb) arrComma() {
	if len(j.b) > 0 && j.b[len(j.b)-1] != '[' {
		j.b = append(j.b, ',')
	}
}

func (j *jb) elem()    { j.arrComma() }
func (j *jb) elemObj() { j.arrComma(); j.b = append(j.b, '{') }
func (j *jb) key(k string) {
	j.objComma()
	j.b = appendJSONString(j.b, k)
	j.b = append(j.b, ':')
}
func (j *jb) openObj(k string) { j.key(k); j.b = append(j.b, '{') }
func (j *jb) openArr(k string) { j.key(k); j.b = append(j.b, '[') }

func (j *jb) kv(k, v string) {
	if v != "" {
		j.key(k)
		j.b = appendJSONString(j.b, v)
	}
}

func (j *jb) kvAlways(k, v string) { j.key(k); j.b = appendJSONString(j.b, v) }
func (j *jb) kvInt(k string, v int) {
	j.key(k)
	j.b = strconv.AppendInt(j.b, int64(v), 10)
}
func (j *jb) kvIntPtr(k string, v *int) {
	if v != nil {
		j.kvInt(k, *v)
	}
}
func (j *jb) kvBool(k string, v bool) {
	j.key(k)
	j.b = strconv.AppendBool(j.b, v)
}
func (j *jb) kvBoolPtr(k string, v *bool) {
	if v != nil {
		j.kvBool(k, *v)
	}
}
func (j *jb) kvFloat(k string, v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		j.err = errors.New("json: unsupported value: NaN or Inf")
		return
	}
	j.key(k)
	j.b = strconv.AppendFloat(j.b, v, 'g', -1, 64)
}
func (j *jb) kvFloatPtr(k string, v *float64) {
	if v == nil || j.err != nil {
		return
	}
	if math.IsNaN(*v) || math.IsInf(*v, 0) {
		j.err = errors.New("json: unsupported value: NaN or Inf")
		return
	}
	j.key(k)
	j.b = strconv.AppendFloat(j.b, *v, 'g', -1, 64)
}
func (j *jb) kvRaw(k string, raw json.RawMessage) {
	if t := bytes.TrimSpace(raw); len(t) > 0 && json.Valid(t) {
		j.key(k)
		j.b = append(j.b, t...)
	}
}
func (j *jb) kvCC(raw json.RawMessage) { j.kvRaw("cache_control", raw) }
func (j *jb) kvMarshal(k string, v any) {
	if v == nil || j.err != nil {
		return
	}
	raw, err := json.Marshal(v)
	if err != nil {
		j.err = err
		return
	}
	j.key(k)
	j.b = append(j.b, raw...)
}
func (j *jb) kvStrArr(k string, xs []string) {
	if len(xs) == 0 {
		return
	}
	j.openArr(k)
	for i, s := range xs {
		if i > 0 {
			j.b = append(j.b, ',')
		}
		j.b = appendJSONString(j.b, s)
	}
	j.b = append(j.b, ']')
}
func (j *jb) kvValidObj(k, s string) {
	j.key(k)
	j.b = appendValidObjBytes(j.b, s)
}
func (j *jb) result() ([]byte, error) {
	if j.err != nil {
		return nil, j.err
	}
	return j.b, nil
}

func appendOpenAIMediaPart(b []byte, m *MediaPart, isResponses bool) []byte {
	j := jb{b: b}
	switch m.MediaType {
	case "audio":
		fmtName := strings.TrimPrefix(strings.ToLower(m.MimeType), "audio/")
		if fmtName == "" || fmtName == strings.ToLower(m.MimeType) {
			fmtName = "wav"
		}
		j.b = append(j.b, `{"type":"input_audio","input_audio":{"data":`...)
		j.b = appendJSONString(j.b, m.Data)
		j.kvAlways("format", fmtName)
		return append(j.b, "}}"...)
	case "video":
		j.b = append(j.b, `{"type":"video_url","video_url":{"url":`...)
		j.b = appendJSONString(j.b, appendMediaDataURI(m, "video/mp4"))
		if m.FPS != nil && *m.FPS > 0 {
			j.kvInt("fps", *m.FPS)
		}
		return append(j.b, "}}"...)
	default:
		if isResponses {
			j.b = append(j.b, `{"type":"input_file"`...)
			if m.Data != "" {
				j.kvAlways("file_data", appendMediaDataURI(m, "application/pdf"))
			}
			j.kv("file_url", m.URL)
			j.kv("file_id", m.FileID)
			j.kv("filename", m.Filename)
			return append(j.b, '}')
		}
		j.b = append(j.b, `{"type":"file","file":{`...)
		j.kv("file_data", appendMediaDataURI(m, "application/pdf"))
		j.kv("file_id", m.FileID)
		j.kv("filename", m.Filename)
		return append(j.b, "}}"...)
	}
}

func parseMediaRef(mediaType, defaultMime, dataOrURI, fallbackURL, fileID, filename string, fps *int) *MediaPart {
	mp := &MediaPart{MediaType: mediaType, MimeType: defaultMime, FileID: fileID, Filename: filename, FPS: fps}
	if mime, b64, ok := parseDataURI(dataOrURI); ok {
		if mime != "" {
			mp.MimeType = mime
		}
		mp.Data = b64
	} else if fallbackURL != "" {
		mp.URL = fallbackURL
	}
	if mp.Data == "" && mp.URL == "" && mp.FileID == "" {
		return nil
	}
	return mp
}

func parseGeminiUsageRaw(v []byte) Usage {
	u := Usage{Protocol: PGemini, Counted: true}
	_ = jsonForEachField(v, func(uk, uv []byte) bool {
		switch string(uk) {
		case "promptTokenCount":
			u.Prompt, _ = jsonParseInt(uv)
		case "candidatesTokenCount":
			u.Completion, _ = jsonParseInt(uv)
		case "thoughtsTokenCount":
			u.Reasoning, _ = jsonParseInt(uv)
		case "cachedContentTokenCount":
			u.CachedRead, _ = jsonParseInt(uv)
		}
		return true
	})
	return u
}
