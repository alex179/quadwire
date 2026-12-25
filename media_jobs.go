package quadwire

import (
	"encoding/json"
	"strings"
)

// MediaJobRequest is the canonical IR for asynchronous image or video generation
// task submissions across OpenAI Videos/Images, Volcengine Ark Seedance/Seedream,
// DashScope Wanx, and Google Gemini Veo.
type MediaJobRequest struct {
	Kind        string // "video" | "image"
	Model       string
	Prompt      string
	AspectRatio string
	DurationSec int
	Resolution  string
	ImageURL    string
}

// MediaJobStatus normalizes asynchronous generation task states and outputs
// across vendors.
type MediaJobStatus struct {
	ID         string
	Status     string // "queued" | "running" | "succeeded" | "failed"
	OutputURLs []string
	Error      string
}

// ParseMediaJob decodes a vendor media generation request into MediaJobRequest.
func ParseMediaJob(dialect string, body []byte) (*MediaJobRequest, error) {
	switch strings.ToLower(strings.TrimSpace(dialect)) {
	case DialectQwen:
		var q struct {
			Model string `json:"model"`
			Input struct {
				Prompt string `json:"prompt"`
				ImgURL string `json:"img_url"`
			} `json:"input"`
			Params *struct {
				Size     string `json:"size"`
				Duration int    `json:"duration"`
			} `json:"parameters"`
		}
		if err := json.Unmarshal(body, &q); err != nil {
			return nil, err
		}
		req := &MediaJobRequest{Kind: "image", Model: q.Model, Prompt: q.Input.Prompt, ImageURL: q.Input.ImgURL}
		if q.Params != nil {
			req.Resolution, req.DurationSec = q.Params.Size, q.Params.Duration
		}
		if lm := strings.ToLower(q.Model); strings.Contains(lm, "t2v") || strings.Contains(lm, "i2v") || req.DurationSec > 0 {
			req.Kind = "video"
		}
		return req, nil
	case DialectGemini, DialectVertex:
		var g struct {
			Instances []struct {
				Prompt string `json:"prompt"`
			} `json:"instances"`
			Params *struct {
				Ratio    string `json:"aspectRatio"`
				Duration int    `json:"durationSeconds"`
				Res      string `json:"resolution"`
			} `json:"parameters"`
		}
		if err := json.Unmarshal(body, &g); err != nil {
			return nil, err
		}
		req := &MediaJobRequest{Kind: "video"}
		if len(g.Instances) > 0 {
			req.Prompt = g.Instances[0].Prompt
		}
		if g.Params != nil {
			req.AspectRatio, req.DurationSec, req.Resolution = g.Params.Ratio, g.Params.Duration, g.Params.Res
		}
		return req, nil
	case DialectDoubao:
		var v struct {
			Model    string `json:"model"`
			Prompt   string `json:"prompt"`
			Size     string `json:"size"`
			Ratio    string `json:"ratio"`
			Duration int    `json:"duration"`
			Content  []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				ImageURL *struct {
					URL string `json:"url"`
				} `json:"image_url"`
			} `json:"content"`
		}
		if err := json.Unmarshal(body, &v); err != nil {
			return nil, err
		}
		req := &MediaJobRequest{Kind: "image", Model: v.Model, Prompt: v.Prompt, Resolution: v.Size, AspectRatio: v.Ratio, DurationSec: v.Duration}
		if len(v.Content) > 0 || v.Duration > 0 || strings.Contains(strings.ToLower(v.Model), "seedance") {
			req.Kind = "video"
			for _, c := range v.Content {
				if c.Type == "text" && c.Text != "" {
					req.Prompt = c.Text
				}
				if c.Type == "image_url" && c.ImageURL != nil {
					req.ImageURL = c.ImageURL.URL
				}
			}
		}
		return req, nil
	default:
		var o struct {
			Model   string `json:"model"`
			Prompt  string `json:"prompt"`
			Size    string `json:"size"`
			Seconds int    `json:"seconds"`
			Ratio   string `json:"aspect_ratio"`
		}
		if err := json.Unmarshal(body, &o); err != nil {
			return nil, err
		}
		kind := "image"
		if o.Seconds > 0 || strings.Contains(strings.ToLower(o.Model), "sora") {
			kind = "video"
		}
		return &MediaJobRequest{Kind: kind, Model: o.Model, Prompt: o.Prompt, Resolution: o.Size, DurationSec: o.Seconds, AspectRatio: o.Ratio}, nil
	}
}

func setNonEmpty(m map[string]any, k, v string) {
	if v != "" {
		m[k] = v
	}
}

func setPosInt(m map[string]any, k string, v int) {
	if v > 0 {
		m[k] = v
	}
}

// BuildMediaJob encodes a MediaJobRequest into a vendor-specific payload.
func BuildMediaJob(dialect string, r *MediaJobRequest) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(dialect)) {
	case DialectQwen:
		in := map[string]any{"prompt": r.Prompt}
		setNonEmpty(in, "img_url", r.ImageURL)
		params := map[string]any{}
		setNonEmpty(params, "size", r.Resolution)
		setPosInt(params, "duration", r.DurationSec)
		out := map[string]any{"model": r.Model, "input": in}
		if len(params) > 0 {
			out["parameters"] = params
		}
		return json.Marshal(out)
	case DialectGemini, DialectVertex:
		params := map[string]any{}
		setNonEmpty(params, "aspectRatio", r.AspectRatio)
		setPosInt(params, "durationSeconds", r.DurationSec)
		setNonEmpty(params, "resolution", r.Resolution)
		out := map[string]any{"instances": []map[string]any{{"prompt": r.Prompt}}}
		if len(params) > 0 {
			out["parameters"] = params
		}
		return json.Marshal(out)
	case DialectDoubao:
		if r.Kind == "video" {
			content := []map[string]any{{"type": "text", "text": r.Prompt}}
			if r.ImageURL != "" {
				content = append(content, map[string]any{"type": "image_url", "image_url": map[string]any{"url": r.ImageURL}})
			}
			out := map[string]any{"model": r.Model, "content": content}
			setNonEmpty(out, "ratio", r.AspectRatio)
			setPosInt(out, "duration", r.DurationSec)
			return json.Marshal(out)
		}
		out := map[string]any{"model": r.Model, "prompt": r.Prompt}
		setNonEmpty(out, "size", r.Resolution)
		return json.Marshal(out)
	default:
		out := map[string]any{"model": r.Model, "prompt": r.Prompt}
		setNonEmpty(out, "size", r.Resolution)
		setPosInt(out, "seconds", r.DurationSec)
		setNonEmpty(out, "aspect_ratio", r.AspectRatio)
		return json.Marshal(out)
	}
}

func normMediaJobStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "queued", "pending":
		return "queued"
	case "running", "in_progress", "processing":
		return "running"
	case "succeeded", "completed", "done":
		return "succeeded"
	case "failed", "error", "cancelled":
		return "failed"
	default:
		return raw
	}
}

// DecodeMediaJobStatus parses task poll responses from OpenAI, Ark, DashScope,
// or Gemini Veo long-running operations into a normalized MediaJobStatus.
func DecodeMediaJobStatus(dialect string, body []byte) (*MediaJobStatus, error) {
	switch strings.ToLower(strings.TrimSpace(dialect)) {
	case DialectQwen:
		var qRaw struct {
			Output struct {
				TaskID     string `json:"task_id"`
				TaskStatus string `json:"task_status"`
				VideoURL   string `json:"video_url"`
				Message    string `json:"message"`
				Results    []struct {
					URL string `json:"url"`
				} `json:"results"`
			} `json:"output"`
		}
		if err := json.Unmarshal(body, &qRaw); err != nil {
			return nil, err
		}
		st := &MediaJobStatus{ID: qRaw.Output.TaskID, Status: normMediaJobStatus(qRaw.Output.TaskStatus), Error: qRaw.Output.Message}
		if qRaw.Output.VideoURL != "" {
			st.OutputURLs = append(st.OutputURLs, qRaw.Output.VideoURL)
		}
		for _, r := range qRaw.Output.Results {
			if r.URL != "" {
				st.OutputURLs = append(st.OutputURLs, r.URL)
			}
		}
		return st, nil
	case DialectGemini, DialectVertex:
		var g struct {
			Name  string `json:"name"`
			Done  bool   `json:"done"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Response *struct {
				GenerateVideoResponse *struct {
					GeneratedSamples []struct {
						Video *struct {
							URI string `json:"uri"`
						} `json:"video"`
					} `json:"generatedSamples"`
				} `json:"generateVideoResponse"`
			} `json:"response"`
		}
		if err := json.Unmarshal(body, &g); err != nil {
			return nil, err
		}
		st := &MediaJobStatus{ID: g.Name, Status: "running"}
		if g.Done {
			st.Status = "succeeded"
			if g.Error != nil {
				st.Status, st.Error = "failed", g.Error.Message
			}
		}
		if g.Response != nil && g.Response.GenerateVideoResponse != nil {
			for _, s := range g.Response.GenerateVideoResponse.GeneratedSamples {
				if s.Video != nil && s.Video.URI != "" {
					st.OutputURLs = append(st.OutputURLs, s.Video.URI)
				}
			}
		}
		return st, nil
	default:
		var v struct {
			ID      string `json:"id"`
			Status  string `json:"status"`
			URL     string `json:"url"`
			Content *struct {
				VideoURL string `json:"video_url"`
			} `json:"content"`
			Data []struct {
				URL string `json:"url"`
			} `json:"data"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &v); err != nil {
			return nil, err
		}
		st := &MediaJobStatus{ID: v.ID, Status: normMediaJobStatus(v.Status)}
		if st.Status == "" && (len(v.Data) > 0 || v.URL != "") {
			st.Status = "succeeded"
		}
		if v.URL != "" {
			st.OutputURLs = append(st.OutputURLs, v.URL)
		}
		if v.Content != nil && v.Content.VideoURL != "" {
			st.OutputURLs = append(st.OutputURLs, v.Content.VideoURL)
		}
		for _, d := range v.Data {
			if d.URL != "" {
				st.OutputURLs = append(st.OutputURLs, d.URL)
			}
		}
		if v.Error != nil {
			st.Error = v.Error.Message
		}
		return st, nil
	}
}
