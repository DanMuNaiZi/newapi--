package service

import (
	"net"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

// BuildTaskPluginView converts a persisted task into the deliberately narrow
// public shape permitted at JavaScript plugin boundaries.
func BuildTaskPluginView(task *model.Task) (dto.TaskView, error) {
	createdAt := task.CreatedAt
	if createdAt == 0 {
		createdAt = task.SubmitTime
	}
	view := dto.TaskView{
		TaskID:     task.TaskID,
		Platform:   string(task.Platform),
		Status:     string(task.Status),
		Progress:   task.Progress,
		FailReason: task.FailReason,
		CreatedAt:  createdAt,
		UpdatedAt:  task.UpdatedAt,
		FinishedAt: task.FinishTime,
	}
	if task.Status == model.TaskStatusFailure {
		view.FailReason = SanitizeTaskFailureReason(task)
		// Failed snapshots may contain arbitrary provider HTTP diagnostics. Project
		// only the public video contract; never hand the presenter the raw body.
		if data := publicFailedTaskData(task); len(data) != 0 {
			view.Data = data
		}
		return view, nil
	}
	if len(task.Data) > 0 {
		if err := common.Unmarshal(task.Data, &view.Data); err != nil {
			return dto.TaskView{}, err
		}
		view.Data = replacePrivateTaskID(view.Data, task.PrivateData.UpstreamTaskID, task.TaskID)
	}
	return view, nil
}

var videoDisplayFormat = regexp.MustCompile(`^(?:[0-9]{1,5}p|[0-9]{1,5}[x:][0-9]{1,5}|sd|hd|fhd|uhd|[248]k)$`)

func publicFailedTaskData(task *model.Task) map[string]any {
	var raw map[string]any
	if len(task.Data) == 0 || common.Unmarshal(task.Data, &raw) != nil {
		return nil
	}
	result := make(map[string]any)
	for _, key := range []string{"url", "video_url", "thumbnail_url"} {
		if v, ok := raw[key].(string); ok && publicTaskMediaURL(task, v) {
			result[key] = v
		}
	}
	if refs, ok := raw["reference_images"].([]any); ok {
		urls := make([]string, 0, len(refs))
		for _, val := range refs {
			if v, ok := val.(string); ok && publicTaskMediaURL(task, v) {
				urls = append(urls, v)
			}
		}
		if len(urls) > 0 || len(refs) == 0 {
			result["reference_images"] = urls
		}
	}
	if metadata, ok := raw["metadata"].(map[string]any); ok {
		public := make(map[string]string)
		for _, key := range []string{"url", "URL", "video_url", "thumbnail_url"} {
			if v, ok := metadata[key].(string); ok && publicTaskMediaURL(task, v) {
				public[key] = v
			}
		}
		if len(public) > 0 {
			result["metadata"] = public
		}
	}
	if seconds, ok := raw["seconds"].(float64); ok && seconds >= 0 {
		result["seconds"] = seconds
	}
	for _, key := range []string{"resolution", "aspect_ratio"} {
		if v, ok := raw[key].(string); ok && videoDisplayFormat.MatchString(strings.ToLower(v)) && projectTaskFailureReason(task, v) == v {
			result[key] = v
		}
	}
	if provider, ok := raw["provider_payload"].(map[string]any); ok {
		public := make(map[string]any)
		if _, ok := provider["task_id"].(string); ok && task.TaskID != "" {
			public["task_id"] = task.TaskID
		}
		if items, ok := provider["items"].([]any); ok {
			out := make([]map[string]any, 0, len(items))
			for _, item := range items {
				fields, _ := item.(map[string]any)
				summary := map[string]any{}
				if flag, ok := fields["enabled"].(bool); ok {
					summary["enabled"] = flag
				}
				if n, ok := fields["count"].(float64); ok {
					summary["count"] = n
				}
				if v, ok := fields["value"]; ok {
					switch v.(type) {
					case nil, bool, float64:
						summary["value"] = v
					}
				}
				if len(summary) > 0 {
					out = append(out, summary)
				}
			}
			if len(out) > 0 || len(items) == 0 {
				public["items"] = out
			}
		}
		if len(public) > 0 {
			result["provider_payload"] = public
		}
	}
	if failure, ok := raw["error"].(map[string]any); ok {
		public := make(map[string]any)
		for _, key := range []string{"code", "message"} {
			if v, ok := failure[key].(string); ok && v != "" {
				text := strings.TrimSpace(v)
				if strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[") {
					continue
				}
				public[key] = projectTaskFailureReason(task, text)
			}
		}
		if detail, ok := failure["detail"].(map[string]any); ok {
			if retry, ok := detail["retryable"].(bool); ok {
				public["detail"] = map[string]bool{"retryable": retry}
			}
		}
		if len(public) > 0 {
			result["error"] = public
		}
	}
	return result
}

// Public result URLs are returned, not fetched. Do not rewrite a URL containing
// a credential or private identifier into a new, potentially broken link.
func publicTaskMediaURL(task *model.Task, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Hostname() == "" || u.Fragment != "" || strings.ContainsAny(raw, "\\\r\n\t ") {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip := net.ParseIP(host); ip != nil {
		if !ip.IsGlobalUnicast() || common.IsPrivateIP(ip) {
			return false
		}
	} else if !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return false
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil || strings.IndexFunc(decoded, unicode.IsControl) >= 0 || strings.Contains(decoded, "\\") {
		return false
	}
	if key := task.PrivateData.Key; key != "" && strings.Contains(decoded, key) {
		return false
	}
	if id := task.PrivateData.UpstreamTaskID; id != "" && id != task.TaskID && strings.Contains(decoded, id) {
		return false
	}
	if mapped := task.Properties.UpstreamModelName; mapped != "" && mapped != task.Properties.OriginModelName && strings.Contains(decoded, mapped) {
		return false
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	for key := range query {
		switch strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(key)) {
		case "key", "apikey", "authorization", "proxyauthorization", "password", "token", "sessiontoken", "accesstoken", "refreshtoken", "clientsecret", "privatekey", "credential":
			return false
		}
	}
	return true
}

// replacePrivateTaskID rewrites exact private IDs only in known task-ID fields.
// Map keys and opaque strings, including URLs containing the ID, are preserved.
func replacePrivateTaskID(value any, privateTaskID, publicTaskID string) any {
	if privateTaskID == "" || privateTaskID == publicTaskID {
		return value
	}
	switch typed := value.(type) {
	case []any:
		replaced := make([]any, len(typed))
		for index, item := range typed {
			replaced[index] = replacePrivateTaskID(item, privateTaskID, publicTaskID)
		}
		return replaced
	case map[string]any:
		replaced := make(map[string]any, len(typed))
		for key, item := range typed {
			if (key == "id" || key == "task_id" || key == "taskId") && item == privateTaskID {
				replaced[key] = publicTaskID
				continue
			}
			replaced[key] = replacePrivateTaskID(item, privateTaskID, publicTaskID)
		}
		return replaced
	default:
		return value
	}
}
