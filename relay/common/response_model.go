package common

import "strings"

// ResponseModel records upstream declarations before response conversion. It is
// diagnostic only: it must never change routing, pricing, or downstream output.
// Only the three names are stored; whether they disagree is computed on demand
// so every consumer applies the current comparison rule to old rows as well.
type ResponseModel struct {
	RequestedModel string `json:"requested_model"`
	UpstreamModel  string `json:"upstream_model"`
	ReturnedModel  string `json:"returned_model"`
}

// matches reports whether an upstream declaration is compatible with the
// requested or upstream model: equal ignoring case, a non-dated variant name
// that extends it, or the same name behind a provider path such as
// "deepseek/deepseek-v4.1-flash". A dated snapshot is deliberately treated as
// a mismatch so operators can see when an alias resolved to a concrete
// revision such as "gpt-4o-2024-08-06".
func (r *ResponseModel) matches(model string) bool {
	returned := strings.ToLower(strings.TrimSpace(model))
	for _, expected := range []string{r.RequestedModel, r.UpstreamModel} {
		expected = strings.ToLower(strings.TrimSpace(expected))
		if expected == "" {
			continue
		}
		if returned == expected || strings.HasSuffix(returned, expected) {
			return true
		}
		if strings.HasPrefix(returned, expected) && !isDatedModelSnapshotSuffix(returned[len(expected):]) {
			return true
		}
	}
	return false
}

func isDatedModelSnapshotSuffix(suffix string) bool {
	if len(suffix) != len("-2006-01-02") || suffix[0] != '-' {
		return false
	}
	for i, char := range suffix {
		switch {
		case i == 0 || i == 5 || i == 8:
			if char != '-' {
				return false
			}
		case char < '0' || char > '9':
			return false
		}
	}
	return true
}

// Mismatch reports whether the retained upstream declaration disagrees with
// both the requested and upstream models.
func (r *ResponseModel) Mismatch() bool {
	return r != nil && r.ReturnedModel != "" && !r.matches(r.ReturnedModel)
}

// ObserveResponseModel retains the first differing model for inspection, with
// mismatches taking priority over provider-path, prefix, or case-only
// differences. A later matching or empty event cannot erase it. Only observe
// upstream declarations, never models synthesized by a response converter.
func (info *RelayInfo) ObserveResponseModel(model string) {
	if info == nil || strings.TrimSpace(model) == "" {
		return
	}
	if info.ResponseModel == nil {
		info.ResponseModel = &ResponseModel{
			RequestedModel: info.OriginModelName,
			UpstreamModel:  info.GetUpstreamModelName(),
		}
	}
	observation := info.ResponseModel
	if observation.Mismatch() {
		return
	}
	if observation.matches(model) && observation.ReturnedModel != "" &&
		observation.ReturnedModel != observation.RequestedModel && observation.ReturnedModel != observation.UpstreamModel {
		return
	}
	observation.ReturnedModel = model
}
