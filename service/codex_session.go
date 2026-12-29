package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/samber/hot"
)

const (
	codexSessionContextKey = "codex_session_protection"
	codexSessionNamespace  = "codex_session:v1:"
	codexSessionDefaultTTL = 7 * 24 * time.Hour
	// A live request must never lose its first-request reservation to normal
	// cache eviction. Redis releases this reservation if the process dies.
	codexSessionReservationTTL = 24 * time.Hour
)

type codexSessionBinding struct {
	ID          string `json:"id"`
	ChannelID   int    `json:"channel_id"`
	Group       string `json:"group"`
	Credential  string `json:"credential,omitempty"`
	KeyIndex    int    `json:"key_index"`
	MultiKey    bool   `json:"multi_key"`
	Unprotected bool   `json:"unprotected,omitempty"`
}

type codexSessionRequest struct {
	scope        string
	keys         []string
	continuation bool
	ttl          time.Duration
	binding      codexSessionBinding
	reservation  string
	expireLocal  *time.Timer
	committed    bool
	fresh        bool
	accepted     bool
}

var codexSessionLocal = struct {
	sync.Mutex
	pending map[string]string
	cache   func() *hot.HotCache[string, string]
}{
	pending: make(map[string]string),
	cache: sync.OnceValue(func() *hot.HotCache[string, string] {
		capacity := operation_setting.GetChannelAffinitySetting().MaxEntries
		if capacity <= 0 {
			capacity = 100_000
		}
		return hot.NewHotCache[string, string](hot.LRU, capacity).WithTTL(time.Hour).WithJanitor().Build()
	}),
}

// The compared values are the complete old records. No read/write race can
// claim an alias or replace a reservation owned by another request.
var codexSessionCompareAndSet = redis.NewScript(`
	for i, key in ipairs(KEYS) do
		if (redis.call('GET', key) or '') ~= ARGV[i] then
			return 0
		end
	end
	local value = ARGV[#KEYS + 1]
	for _, key in ipairs(KEYS) do
		if ARGV[#KEYS + 3] == 'fill' and redis.call('EXISTS', key) == 1 then
			-- Do not renew an existing binding until upstream accepts.
		elseif value == '' then
			redis.call('DEL', key)
		else
			redis.call('PSETEX', key, ARGV[#KEYS + 2], value)
		end
	end
	return 1
`)

func codexSessionCacheRead(keys []string) ([]string, error) {
	values := make([]string, len(keys))
	if len(keys) == 0 {
		return values, nil
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		result, err := common.RDB.MGet(ctx, keys...).Result()
		if err != nil {
			return nil, err
		}
		for i, value := range result {
			values[i], _ = value.(string)
		}
		return values, nil
	}
	codexSessionLocal.Lock()
	defer codexSessionLocal.Unlock()
	for i, key := range keys {
		values[i] = codexSessionLocal.pending[key]
		if values[i] == "" {
			values[i], _, _ = codexSessionLocal.cache().Get(key)
		}
	}
	return values, nil
}

func codexSessionCacheCAS(keys, old []string, value string, ttl time.Duration, mode string) (bool, error) {
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		args := make([]any, 0, len(old)+3)
		for _, item := range old {
			args = append(args, item)
		}
		args = append(args, value, ttl.Milliseconds(), mode)
		result, err := codexSessionCompareAndSet.Run(ctx, common.RDB, keys, args...).Int()
		return result == 1, err
	}
	codexSessionLocal.Lock()
	defer codexSessionLocal.Unlock()
	cache := codexSessionLocal.cache()
	for i, key := range keys {
		current := codexSessionLocal.pending[key]
		if current == "" {
			current, _, _ = cache.Get(key)
		}
		if current != old[i] {
			return false, nil
		}
	}
	for i, key := range keys {
		if mode == "fill" && old[i] != "" {
			continue
		}
		delete(codexSessionLocal.pending, key)
		switch {
		case value == "":
			cache.Delete(key)
		case mode == "reserve":
			codexSessionLocal.pending[key] = value
		default:
			cache.SetWithTTL(key, value, ttl)
		}
	}
	return true, nil
}

func codexSessionDigest(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		// Length framing prevents ambiguity between adjacent scope fields.
		_, _ = fmt.Fprintf(h, "%d:", len(part))
		_, _ = h.Write([]byte(part))
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (s *codexSessionRequest) alias(kind, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	return codexSessionNamespace + codexSessionDigest(s.scope, kind, value)
}

func codexRequestSignals(c *gin.Context, group string) *codexSessionRequest {
	settings := operation_setting.GetChannelAffinitySetting()
	if !settings.Enabled || len(settings.ProtectedChannelIDs) == 0 || c == nil || c.Request == nil {
		return nil
	}
	path := c.Request.URL.Path
	if path != "/v1/responses" && path != "/v1/responses/compact" {
		return nil
	}
	h := c.Request.Header
	userAgent := strings.ToLower(strings.TrimSpace(c.Request.UserAgent()))
	originator := strings.ToLower(strings.TrimSpace(h.Get("Originator")))
	if !strings.HasPrefix(userAgent, "codex") && !strings.HasPrefix(originator, "codex") &&
		h.Get("X-Codex-Turn-State") == "" && h.Get("X-Codex-Turn-Metadata") == "" &&
		h.Get("X-Codex-Beta-Features") == "" && h.Get("X-Codex-Window-Id") == "" {
		return nil
	}

	ttl := time.Duration(settings.ProtectionTTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = codexSessionDefaultTTL
	}
	s := &codexSessionRequest{continuation: path == "/v1/responses/compact", ttl: ttl}
	userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	tokenID := common.GetContextKeyInt(c, constant.ContextKeyTokenId)
	if userID > 0 && tokenID > 0 && group != "" {
		s.scope = fmt.Sprintf("%d:%d:%s", userID, tokenID, group)
	}
	for _, header := range []string{"Thread-Id", "Thread_id"} {
		if key := s.alias("session", h.Get(header)); key != "" && !slices.Contains(s.keys, key) {
			s.keys = append(s.keys, key)
		}
	}
	var previousID string
	if storage, err := common.GetBodyStorage(c); err == nil {
		if fields, err := common.ReadBodyJSONFields(storage, "prompt_cache_key", "previous_response_id"); err == nil && len(fields) == 2 {
			if key := s.alias("session", fields[0].String()); fields[0].Type == ojson.String && key != "" && !slices.Contains(s.keys, key) {
				s.keys = append(s.keys, key)
			}
			if fields[1].Type == ojson.String {
				previousID = fields[1].String()
			}
		}
	}
	if key := s.alias("turn", h.Get("X-Codex-Turn-State")); key != "" {
		s.keys = append(s.keys, key)
		s.continuation = true
	}
	// Codex prompt_cache_key and Thread-Id identify a thread. Session-Id can
	// span multiple threads, so it is only a fallback for older clients.
	if len(s.keys) == 0 {
		for _, header := range []string{"Session-Id", "Session_id"} {
			if key := s.alias("session", h.Get(header)); key != "" && !slices.Contains(s.keys, key) {
				s.keys = append(s.keys, key)
			}
		}
	}
	if key := s.alias("response", previousID); key != "" {
		s.keys = append(s.keys, key)
		s.continuation = true
	}
	if s.scope == "" {
		s.keys = nil
	}
	return s
}

func (s *codexSessionRequest) resolve() error {
	values, err := codexSessionCacheRead(s.keys)
	if err != nil {
		return err
	}
	for _, value := range values {
		if value == "" {
			continue
		}
		var binding codexSessionBinding
		if err := common.UnmarshalJsonStr(value, &binding); err != nil {
			return err
		}
		if binding.ID == "" || (s.binding.ID != "" && s.binding != binding) {
			return errCodexSessionConflict
		}
		s.binding = binding
	}
	if s.binding.ID != "" && (s.binding.Unprotected && s.binding.ChannelID != 0 ||
		!s.binding.Unprotected && s.binding.Credential == "") {
		return errCodexSessionBusy
	}
	return nil
}

var (
	errCodexSessionBusy     = errors.New("codex_session_binding_pending")
	errCodexSessionConflict = errors.New("codex_session_binding_conflict")
)

func codexSessionError(code string, status int) *ChannelSelectError {
	return &ChannelSelectError{Code: types.ErrorCode(code), MessageID: i18n.CodexSessionMessageID(code), StatusCode: status}
}

func codexSessionLookupError(err error) *ChannelSelectError {
	if errors.Is(err, errCodexSessionBusy) || errors.Is(err, errCodexSessionConflict) {
		return codexSessionError(err.Error(), http.StatusConflict)
	}
	return codexSessionError("codex_session_store_unavailable", http.StatusServiceUnavailable)
}

func codexSessionChannelGroup(c *gin.Context, channel *model.Channel, usingGroup, modelName string, pinID int, boundGroup string) string {
	if channel == nil || channel.Status != common.ChannelStatusEnabled {
		return ""
	}
	if ok, _ := model.ChannelSatisfiesFilters(channel, modelName, GetChannelConstraints(c).Filters); !ok {
		return ""
	}
	if pinID != 0 {
		if pinID != channel.Id {
			return ""
		}
		if boundGroup == "" || boundGroup == usingGroup {
			if IsChannelAllowedForPublicPool(usingGroup, modelName, channel.Id) {
				return usingGroup
			}
			return ""
		}
	}
	groups := []string{usingGroup}
	if usingGroup == "auto" {
		groups = GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup))
	}
	for _, group := range groups {
		if boundGroup != "" && group != boundGroup {
			continue
		}
		if model.IsChannelEnabledForGroupModel(group, modelName, channel.Id) && IsChannelAllowedForPublicPool(group, modelName, channel.Id) {
			return group
		}
	}
	return ""
}

func (s *codexSessionRequest) reserve(c *gin.Context, channelID int, group string, pilot bool) *ChannelSelectError {
	s.fresh = true
	s.binding = codexSessionBinding{ID: common.GetUUID(), ChannelID: channelID, Group: group, Unprotected: !pilot}
	if len(s.keys) == 0 {
		s.markSelected(c)
		return nil
	}
	data, err := common.Marshal(s.binding)
	if err != nil {
		return codexSessionLookupError(err)
	}
	reservation := string(data)
	ok, err := codexSessionCacheCAS(s.keys, make([]string, len(s.keys)), reservation, codexSessionReservationTTL, "reserve")
	if err != nil {
		return codexSessionLookupError(err)
	}
	if !ok {
		return codexSessionLookupError(errCodexSessionBusy)
	}
	s.reservation = reservation
	if !common.RedisEnabled || common.RDB == nil {
		keys := slices.Clone(s.keys)
		s.expireLocal = time.AfterFunc(codexSessionReservationTTL, func() {
			codexSessionLocal.Lock()
			defer codexSessionLocal.Unlock()
			for _, key := range keys {
				if codexSessionLocal.pending[key] == reservation {
					delete(codexSessionLocal.pending, key)
				}
			}
		})
	}
	s.markSelected(c)
	return nil
}

func (s *codexSessionRequest) attach(c *gin.Context) *ChannelSelectError {
	data, err := common.Marshal(s.binding)
	if err != nil {
		return codexSessionLookupError(err)
	}
	current := string(data)
	for range 3 {
		old, err := codexSessionCacheRead(s.keys)
		if err != nil {
			return codexSessionLookupError(err)
		}
		if slices.ContainsFunc(old, func(value string) bool { return value != "" && value != current }) {
			return codexSessionLookupError(errCodexSessionConflict)
		}
		if !slices.Contains(old, current) {
			return codexSessionError("codex_session_binding_missing", http.StatusConflict)
		}
		if !slices.Contains(old, "") {
			s.markSelected(c)
			return nil
		}
		ok, err := codexSessionCacheCAS(s.keys, old, current, s.ttl, "fill")
		if err != nil {
			return codexSessionLookupError(err)
		}
		if ok {
			s.markSelected(c)
			return nil
		}
	}
	return codexSessionLookupError(errCodexSessionBusy)
}

func (s *codexSessionRequest) markSelected(c *gin.Context) {
	c.Set(codexSessionContextKey, s)
	if s.binding.Unprotected {
		return
	}
	policy := RequestPolicy(c)
	policy.SessionMode, policy.SessionModeSource = "strict", "codex_session_protection"
	policy.AddEvent(PolicyEvent{ChannelID: s.binding.ChannelID, Decision: PolicyDecision{Action: "select", Reason: "codex_session_protected", Source: policy.SessionModeSource}})
}

func HasProtectedCodexSession(c *gin.Context) bool {
	value, exists := c.Get(codexSessionContextKey)
	return exists && !value.(*codexSessionRequest).binding.Unprotected
}

// SelectCodexSessionRetry records the retry's actual channel for a first turn
// that has not yet reached a protected channel or been accepted by upstream.
func SelectCodexSessionRetry(c *gin.Context, channel *model.Channel, group string) {
	value, exists := c.Get(codexSessionContextKey)
	if !exists {
		return
	}
	s := value.(*codexSessionRequest)
	if s.fresh && !s.accepted && s.binding.Unprotected {
		s.binding.ChannelID, s.binding.Group = channel.Id, group
		s.binding.Unprotected = !slices.Contains(operation_setting.GetChannelAffinitySetting().ProtectedChannelIDs, channel.Id)
		s.markSelected(c)
	}
}

// ProtectCodexSessionOnConnection checks each WebSocket create against an
// already-open connection, without selecting or polling another credential.
func ProtectCodexSessionOnConnection(c *gin.Context, channel *model.Channel, modelName, group, key, previousID string, keyIndex int) *types.NewAPIError {
	usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	s := codexRequestSignals(c, usingGroup)
	if s == nil {
		return nil
	}
	if len(s.keys) == 0 && s.scope != "" && previousID != "" {
		s.keys = append(s.keys, s.alias("response", previousID))
		s.continuation = true
	}
	err := s.resolve()
	isPilot := slices.Contains(operation_setting.GetChannelAffinitySetting().ProtectedChannelIDs, channel.Id)
	var protectionErr *ChannelSelectError
	switch {
	case err != nil && (isPilot || s.binding.ID != "" || errors.Is(err, errCodexSessionConflict)):
		protectionErr = codexSessionLookupError(err)
	case s.binding.ID != "" && s.binding.Unprotected:
		protectionErr = s.attach(c)
	case s.binding.ID != "":
		if !isPilot || s.binding.ChannelID != channel.Id || s.binding.Group != group ||
			s.binding.KeyIndex != keyIndex || s.binding.MultiKey != channel.ChannelInfo.IsMultiKey ||
			s.binding.Credential != codexSessionCredential(channel, key) {
			protectionErr = codexSessionError("codex_session_binding_unavailable", http.StatusServiceUnavailable)
		} else {
			getPreferredChannelByAffinity(c, modelName, usingGroup, false, nil)
			protectionErr = s.attach(c)
		}
	case isPilot && s.continuation:
		protectionErr = codexSessionError("codex_session_binding_missing", http.StatusConflict)
	case isPilot:
		getPreferredChannelByAffinity(c, modelName, usingGroup, false, nil)
		protectionErr = s.reserve(c, channel.Id, group, true)
		if protectionErr == nil {
			s.binding.Credential = codexSessionCredential(channel, key)
			s.binding.KeyIndex, s.binding.MultiKey = keyIndex, channel.ChannelInfo.IsMultiKey
		}
	}
	if protectionErr == nil {
		return nil
	}
	return types.NewErrorWithStatusCode(errors.New(i18n.T(c, protectionErr.MessageID)), protectionErr.Code, protectionErr.StatusCode, types.ErrOptionWithSkipRetry())
}

func codexSessionCredential(channel *model.Channel, key string) string {
	var headerOverride string
	if channel.HeaderOverride != nil {
		headerOverride = *channel.HeaderOverride
	}
	return codexSessionDigest(key, channel.GetBaseURL(), headerOverride, fmt.Sprint(channel.Type))
}

// SelectCodexSessionCredential validates the exact saved credential before an
// upstream attempt. In particular, it never advances a multi-key picker for
// a session that already has a credential.
func SelectCodexSessionCredential(c *gin.Context, channel *model.Channel) (string, int, *types.NewAPIError) {
	s, protected := c.Get(codexSessionContextKey)
	if !protected || s.(*codexSessionRequest).binding.Unprotected {
		return channel.GetNextEnabledKey()
	}
	binding := &s.(*codexSessionRequest).binding
	unavailable := func() (string, int, *types.NewAPIError) {
		const code = "codex_session_credential_unavailable"
		return "", 0, types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.CodexSessionMessageID(code))), code, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	if binding.ChannelID != channel.Id || channel.Status != common.ChannelStatusEnabled {
		return unavailable()
	}
	if binding.Credential == "" {
		key, idx, err := channel.GetNextEnabledKey()
		if err != nil {
			return "", 0, err
		}
		if strings.TrimSpace(key) == "" {
			return unavailable()
		}
		binding.Credential = codexSessionCredential(channel, key)
		binding.KeyIndex, binding.MultiKey = idx, channel.ChannelInfo.IsMultiKey
		return key, idx, nil
	}
	if binding.MultiKey != channel.ChannelInfo.IsMultiKey {
		return unavailable()
	}
	key := channel.Key
	if binding.MultiKey {
		lock := model.GetChannelPollingLock(channel.Id)
		lock.Lock()
		defer lock.Unlock()
		keys := channel.GetKeys()
		if binding.KeyIndex < 0 || binding.KeyIndex >= len(keys) {
			return unavailable()
		}
		if status, exists := channel.ChannelInfo.MultiKeyStatusList[binding.KeyIndex]; exists && status != common.ChannelStatusEnabled {
			return unavailable()
		}
		key = keys[binding.KeyIndex]
	}
	if codexSessionCredential(channel, key) != binding.Credential {
		return unavailable()
	}
	return key, binding.KeyIndex, nil
}

// RecordCodexSessionAcceptance stores the actual selected credential and adds
// upstream identifiers before they are exposed to a client that can reconnect.
func RecordCodexSessionAcceptance(c *gin.Context, responseID, turnState string) {
	value, protected := c.Get(codexSessionContextKey)
	if !protected {
		return
	}
	s := value.(*codexSessionRequest)
	s.accepted = true
	if s.committed && responseID == "" && turnState == "" {
		return
	}
	keys := slices.Clone(s.keys)
	for _, key := range []string{s.alias("response", responseID), s.alias("turn", turnState)} {
		if key != "" && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return
	}
	binding := s.binding
	if binding.Unprotected {
		// A marker exempts the session from protection, without fixing its
		// channel, credentials, or normal affinity policy.
		binding.ChannelID = 0
	}
	data, err := common.Marshal(binding)
	if err == nil && (binding.Unprotected || binding.Credential != "") {
		for range 3 {
			var old []string
			old, err = codexSessionCacheRead(keys)
			if err != nil {
				break
			}
			conflict := slices.ContainsFunc(old, func(value string) bool {
				return value != "" && value != s.reservation && value != string(data)
			})
			if conflict {
				err = errCodexSessionConflict
				break
			}
			var ok bool
			ok, err = codexSessionCacheCAS(keys, old, string(data), s.ttl, "")
			if ok {
				s.keys, s.committed = keys, true
				if s.expireLocal != nil {
					s.expireLocal.Stop()
				}
				return
			}
			if err != nil {
				break
			}
		}
	}
	// Upstream has already accepted this turn. Keep its reservation and
	// deliver/settle the response even if the store is temporarily down.
	common.SysError(common.LogText("failed to persist Codex session binding after upstream acceptance"))
}

func ReleaseCodexSession(c *gin.Context) {
	value, protected := c.Get(codexSessionContextKey)
	if !protected {
		return
	}
	s := value.(*codexSessionRequest)
	if s.reservation == "" || s.accepted {
		return
	}
	if s.expireLocal != nil {
		s.expireLocal.Stop()
	}
	old := make([]string, len(s.keys))
	for i := range old {
		old[i] = s.reservation
	}
	if _, err := codexSessionCacheCAS(s.keys, old, "", 0, ""); err != nil {
		common.SysError(common.LogText("failed to release Codex session reservation"))
	}
}
