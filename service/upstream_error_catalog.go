package service

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

type UpstreamErrorGroup struct {
	GroupKey           string                           `json:"group_key"`
	OriginalStatusCode int                              `json:"original_status_code"`
	ErrorType          string                           `json:"error_type"`
	ErrorCode          string                           `json:"error_code"`
	SampleMessage      string                           `json:"sample_message"`
	OccurrenceCount    int64                            `json:"occurrence_count"`
	ChannelCount       int                              `json:"channel_count"`
	ModelCount         int                              `json:"model_count"`
	VariantCount       int                              `json:"variant_count"`
	FirstSeenTime      int64                            `json:"first_seen_time"`
	LastSeenTime       int64                            `json:"last_seen_time"`
	ByMessage          bool                             `json:"by_message"`
	Configurable       bool                             `json:"configurable"`
	Fallback           dto.UpstreamErrorDisplaySettings `json:"fallback"`
	Rule               model.UpstreamErrorRule          `json:"rule"`
}

type UpstreamErrorQuery struct {
	Keyword  string
	Filter   string
	GroupKey string
	Offset   int
	Size     int
}

// Aggregate only in the management path. The relay only looks up a fixed
// rule in memory; it never scans the catalog or increments counts on read.
func UpstreamErrorCatalog(q UpstreamErrorQuery) ([]UpstreamErrorGroup, int, error) {
	type bucket struct {
		UpstreamErrorGroup
		channels map[int]struct{}
		models   map[string]struct{}
		latest   model.ChannelErrorRecord
		matched  bool
	}
	keyword := strings.ToLower(strings.TrimSpace(q.Keyword))
	groups := make(map[string]*bucket)
	for key, rule := range model.ActiveUpstreamErrorRules() {
		if q.GroupKey != "" && q.GroupKey != key {
			continue
		}
		groups[key] = &bucket{UpstreamErrorGroup: UpstreamErrorGroup{GroupKey: key, Rule: rule}, matched: strings.Contains(strings.ToLower(rule.Message), keyword)}
	}
	err := model.VisitChannelErrorSamples(func(record *model.ChannelErrorRecord) {
		key, byMessage := record.GroupKey()
		if q.GroupKey != "" && q.GroupKey != key {
			return
		}
		group := groups[key]
		if group == nil {
			if q.Filter == "enabled" {
				return
			}
			group = &bucket{UpstreamErrorGroup: UpstreamErrorGroup{GroupKey: key, Rule: model.UpstreamErrorRule{Mode: "inherit"}}}
			groups[key] = group
		}
		if group.VariantCount == 0 {
			group.channels = make(map[int]struct{})
			group.models = make(map[string]struct{})
			group.FirstSeenTime = record.FirstSeenTime
			group.OriginalStatusCode = record.UpstreamStatusCode
			group.ErrorType = record.ErrorType
			group.ErrorCode = record.ErrorCode
			group.ByMessage = byMessage
		}
		group.channels[record.ChannelID] = struct{}{}
		if record.RequestModel != "" {
			group.models[record.RequestModel] = struct{}{}
		}
		group.VariantCount++
		group.OccurrenceCount += record.OccurrenceCount
		group.FirstSeenTime = min(group.FirstSeenTime, record.FirstSeenTime)
		if record.LastSeenTime >= group.LastSeenTime {
			group.LastSeenTime = record.LastSeenTime
			group.latest = *record
		}
		if !group.matched {
			group.matched = keyword == "" || strings.Contains(strings.ToLower(strings.Join([]string{record.ErrorType, record.ErrorCode, strconv.Itoa(record.UpstreamStatusCode), record.SampleMessage}, " ")), keyword)
		}
	})
	if err != nil {
		return nil, 0, err
	}
	keys := make([]string, 0, len(groups))
	for key, g := range groups {
		if g.matched && !(q.Filter == "inherit" && g.Rule.Mode != "inherit") {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(groups[b].LastSeenTime, groups[a].LastSeenTime), cmp.Compare(a, b))
	})
	total := len(keys)
	offset := min(total, max(0, q.Offset))
	keys = keys[offset : offset+min(max(q.Size, 0), total-offset)]
	ids := make([]int, 0, len(keys))
	for _, key := range keys {
		if id := groups[key].latest.ChannelID; id > 0 {
			ids = append(ids, id)
		}
	}
	defaults, err := channelErrorDefaults(ids)
	if err != nil {
		return nil, 0, err
	}
	items := make([]UpstreamErrorGroup, 0, len(keys))
	for _, key := range keys {
		g := groups[key]
		g.Configurable = g.VariantCount > 0 && (!g.ByMessage || strings.TrimSpace(g.latest.SampleMessage) != "")
		g.ChannelCount = len(g.channels)
		g.ModelCount = len(g.models)
		g.SampleMessage = common.SanitizeUpstreamErrorMessage(g.latest.SampleMessage)
		g.Fallback = (&ChannelErrorDisplayPolicy{Record: &g.latest, Default: dto.NormalizeUpstreamErrorDisplaySettings(defaults[g.latest.ChannelID])}).publicSettings()
		items = append(items, g.UpstreamErrorGroup)
	}
	return items, total, nil
}
