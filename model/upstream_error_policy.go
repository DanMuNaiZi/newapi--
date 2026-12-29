package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// One option per published group. Only a fixed public message is persisted,
// never a live provider message or a channel diagnostic.
const upstreamRulePrefix = "upstream_error_display."

var upstreamRules struct {
	sync.RWMutex
	active map[string]UpstreamErrorRule
}

type UpstreamErrorRule struct {
	Mode       string `json:"mode"`
	StatusCode int    `json:"status_code"`
	Message    string `json:"message"`
}

func (r UpstreamErrorRule) Valid() bool {
	if r.Mode != "sample" && r.Mode != "custom" {
		return false
	}
	display := dto.UpstreamErrorDisplaySettings{Message: r.Message, StatusCode: r.StatusCode}
	return display.Validate() == nil && !strings.ContainsRune(r.Message, 0)
}

// GroupKey ignores channel, model and endpoint. An uninformative provider
// code must not let one approved example release all failures of that kind.
func (r ChannelErrorRecord) GroupKey() (string, bool) {
	code := strings.TrimSpace(r.ErrorCode)
	kind := strings.TrimSpace(r.ErrorType)
	byMessage := kind == "new_api_error" || kind == "task_failure" || kind == "task_stream_failure"
	switch strings.ToLower(code) {
	case "", "null", "error", "unknown", "unknown_error", "server_error", "upstream_error", "internal_server_error",
		"bad_response_status_code", "invalid_request", "invalid_request_error", "api_error", "bad_request", "do_request_failed":
		byMessage = true
	}
	if _, err := strconv.Atoi(code); err == nil {
		byMessage = true
	}
	fields := []string{strconv.Itoa(r.UpstreamStatusCode), kind, code}
	if byMessage {
		fields = append(fields, common.NormalizeChannelErrorMessage(truncateChannelErrorSample(r.SampleMessage)))
	}
	encoded, _ := common.Marshal(fields)
	hash := sha256.Sum256(encoded)
	return hex.EncodeToString(hash[:]), byMessage
}

func CurrentUpstreamErrorRule(key string) UpstreamErrorRule {
	upstreamRules.RLock()
	defer upstreamRules.RUnlock()
	if rule, ok := upstreamRules.active[key]; ok {
		return rule
	}
	return UpstreamErrorRule{Mode: "inherit"}
}

// A rule outlives its source channel. Keep it visible for revocation even
// after the last contributing channel (and its error history) is removed.
func ActiveUpstreamErrorRules() map[string]UpstreamErrorRule {
	upstreamRules.RLock()
	defer upstreamRules.RUnlock()
	return maps.Clone(upstreamRules.active)
}

func VisitChannelErrorSamples(visit func(*ChannelErrorRecord)) error {
	var rows []ChannelErrorRecord
	return DB.Select("id", "channel_id", "request_model", "upstream_status_code", "error_type", "error_code",
		"sample_message", "occurrence_count", "first_seen_time", "last_seen_time", "display_mode", "display_status_code", "display_message").
		FindInBatches(&rows, 500, func(_ *gorm.DB, _ int) error {
			for i := range rows {
				visit(&rows[i])
			}
			return nil
		}).Error
}

func ValidUpstreamErrorKey(key string) bool {
	if len(key) != sha256.Size*2 || key != strings.ToLower(key) {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil
}

func loadUpstreamErrorRules(options []*Option) {
	rules := make(map[string]UpstreamErrorRule)
	for _, option := range options {
		key, ok := strings.CutPrefix(option.Key, upstreamRulePrefix)
		if !ok || !ValidUpstreamErrorKey(key) {
			continue
		}
		var rule UpstreamErrorRule
		if common.UnmarshalJsonStr(option.Value, &rule) == nil && rule.Valid() {
			rules[key] = rule
		}
	}
	upstreamRules.Lock()
	upstreamRules.active = rules
	upstreamRules.Unlock()
}

func SaveUpstreamErrorRule(key string, rule UpstreamErrorRule) error {
	if !ValidUpstreamErrorKey(key) || (rule.Mode != "inherit" && !rule.Valid()) {
		return errors.New("invalid upstream error rule")
	}
	// Serialize with LoadOptionsFromDatabase so an older reload cannot
	// overwrite a publication. Separate option keys avoid lost updates.
	requestPolicyOptionMutex.Lock()
	defer requestPolicyOptionMutex.Unlock()
	opt := Option{Key: upstreamRulePrefix + key}
	if rule.Mode == "inherit" {
		if err := DB.Delete(&opt).Error; err != nil {
			return err
		}
	} else {
		value, err := common.Marshal(rule)
		if err != nil {
			return err
		}
		opt.Value = string(value)
		if err := DB.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value"}),
		}).Create(&opt).Error; err != nil {
			return err
		}
	}
	upstreamRules.Lock()
	if upstreamRules.active == nil {
		upstreamRules.active = make(map[string]UpstreamErrorRule)
	}
	if rule.Mode == "inherit" {
		delete(upstreamRules.active, key)
	} else {
		upstreamRules.active[key] = rule
	}
	upstreamRules.Unlock()
	BumpSyncTopic(SyncTopicOptions)
	return nil
}
