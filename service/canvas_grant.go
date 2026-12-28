package service

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	canvasGrantUse    = "canvas_grant"
	canvasGrantPrefix = canvasGrantUse + "_"
	canvasGrantType   = "canvas-grant+jwt"
	canvasGrantTTL    = 5 * time.Minute
)

var (
	ErrCanvasUnavailable           = errors.New("canvas integration is unavailable")
	ErrCanvasModelTokenUnavailable = errors.New("canvas model token unavailable")
	canvasDNSLabel                 = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

type CanvasGrant struct {
	Token        string `json:"token,omitempty"`
	UserID       int    `json:"user_id"`
	Origin       string `json:"origin"`
	ExpiresAt    int64  `json:"expires_at"`
	SessionID    string `json:"-"`
	boardTokenID int
}

type canvasGrantClaims struct {
	TokenID      int `json:"model_token_id,omitempty"`
	BoardTokenID int `json:"board_model_token_id,omitempty"`
	authClaims
}

func CanvasOrigin() string {
	raw := strings.TrimSpace(os.Getenv("CANVAS_ORIGIN"))
	origin, err := common.NormalizeOrigin(raw)
	if err != nil || raw != origin {
		return ""
	}
	parsed, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	if port := parsed.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 || strconv.FormatUint(number, 10) != port {
			return ""
		}
	}
	host := parsed.Hostname()
	ip, ipErr := netip.ParseAddr(host)
	if ipErr == nil && (ip.Zone() != "" || ip.String() != host) {
		return ""
	}
	if ipErr != nil {
		if len(host) > 253 {
			return ""
		}
		for label := range strings.SplitSeq(host, ".") {
			if !canvasDNSLabel.MatchString(label) {
				return ""
			}
		}
		// Numeric final labels can be interpreted by browsers as IPv4 literals.
		// Accept only the canonical netip spelling for numeric hosts.
		lastLabel := host[strings.LastIndexByte(host, '.')+1:]
		if _, err := strconv.ParseUint(lastLabel, 10, 64); err == nil {
			return ""
		}
		if hex, ok := strings.CutPrefix(lastLabel, "0x"); ok {
			if _, err := strconv.ParseUint(hex, 16, 64); err == nil || hex == "" {
				return ""
			}
		}
	}
	if parsed.Scheme == "https" || (parsed.Scheme == "http" && (host == "localhost" || ip.IsLoopback())) {
		return origin
	}
	return ""
}

func IsCanvasGrant(raw string) bool {
	return strings.HasPrefix(raw, canvasGrantPrefix)
}

// canvasModelTokenID binds a personal credential to the eligible model catalog.
// Requests keep that binding until the next grant is issued.
func canvasModelTokenID(user *model.UserBase, clientIP net.IP, now int64, selectedID int, checkFunds bool, loadGroupModels func(string) ([]string, error)) (int, error) {
	usableGroups := GetUserUsableGroups(user.Group)
	if user.Group == PublicPoolGroup && !GetPublicPoolStatus().Available {
		return 0, nil
	}
	groupModels := make(map[string][]string)
	fallbackID := 0
	const pageSize = 100
	for offset := 0; ; offset += pageSize {
		tokens, err := model.GetAllUserTokens(user.Id, offset, pageSize)
		if err != nil {
			return 0, err
		}
		for _, token := range tokens {
			if selectedID != 0 && token.Id != selectedID {
				continue
			}
			allowedStatus := token.Status == common.TokenStatusEnabled || !checkFunds && token.Status == common.TokenStatusExhausted
			if token.Key == "" || !allowedStatus || (token.ExpiredTime != -1 && token.ExpiredTime < now) || (checkFunds && !token.UnlimitedQuota && token.RemainQuota <= 0) {
				continue
			}
			if ips := token.GetIpLimits(); len(ips) > 0 && (clientIP == nil || !common.IsIpInCIDRList(clientIP, ips)) {
				continue
			}
			ownGroup := token.Group == "" || token.Group == user.Group
			if !ownGroup && fallbackID != 0 {
				continue
			}
			if token.Group != "" {
				if _, allowed := usableGroups[token.Group]; !allowed || (token.Group != "auto" && !ratio_setting.ContainsGroupRatio(token.Group)) {
					continue
				}
			}
			groups := []string{user.Group}
			switch token.Group {
			case "":
			case "auto":
				if token.AutoGroups == "" {
					groups = GetUserAutoGroup(user.Group)
				} else {
					configured, err := token.GetAutoGroups()
					if err != nil {
						continue
					}
					groups = FilterUserTokenAutoGroups(user.Group, configured)
				}
			default:
				groups[0] = token.Group
			}
			var limits map[string]bool
			if token.ModelLimitsEnabled {
				limits = token.GetModelLimitsMap()
			}
			for _, group := range groups {
				models, loaded := groupModels[group]
				if !loaded {
					models, err = loadGroupModels(group)
					if err != nil {
						return 0, err
					}
					groupModels[group] = models
				}
				for _, name := range models {
					if TokenAllowsModelName(name, limits) {
						if ownGroup || selectedID != 0 {
							return token.Id, nil
						}
						fallbackID = token.Id
						break
					}
				}
				if !ownGroup && fallbackID != 0 {
					break
				}
			}
		}
		if len(tokens) < pageSize {
			return fallbackID, nil
		}
	}
}

func IssueCanvasGrant(identity AuthIdentity, clientIP net.IP, selectedID int, modelIsPriced func(string) bool, loadBoardGroupModels func(string) ([]string, error)) (CanvasGrant, error) {
	origin := CanvasOrigin()
	if origin == "" {
		return CanvasGrant{}, ErrCanvasUnavailable
	}
	session, user, err := ValidateLoginSession(identity)
	if err != nil {
		return CanvasGrant{}, err
	}

	now := time.Now().Truncate(time.Second)
	acceptUnpriced := operation_setting.SelfUseModeEnabled || user.GetSetting().AcceptUnsetRatioModel
	tokenID, err := canvasModelTokenID(user, clientIP, now.Unix(), selectedID, true, func(group string) ([]string, error) {
		models := model.GetGroupEnabledModels(group)
		if acceptUnpriced {
			return models, nil
		}
		priced := models[:0]
		for _, name := range models {
			if modelIsPriced(name) {
				priced = append(priced, name)
			}
		}
		return priced, nil
	})
	if err != nil {
		return CanvasGrant{}, err
	}
	if selectedID != 0 && tokenID != selectedID {
		return CanvasGrant{}, ErrCanvasModelTokenUnavailable
	}
	// Only automatic selection may use a separate credential for shared images.
	// Board endpoints still enforce their own model and payment restrictions.
	boardTokenID := selectedID
	if selectedID == 0 && loadBoardGroupModels != nil && len(os.Getenv("CANVAS_INTERNAL_SECRET")) >= 32 {
		boardTokenID, err = canvasModelTokenID(user, clientIP, now.Unix(), 0, false, loadBoardGroupModels)
		if err != nil {
			return CanvasGrant{}, err
		}
	}

	expiresAt := min(now.Add(canvasGrantTTL).Unix(), session.ExpiresAt)
	if expiresAt <= time.Now().Unix() {
		return CanvasGrant{}, ErrAuthTokenExpired
	}
	claims := canvasGrantClaims{
		TokenID:      tokenID,
		BoardTokenID: boardTokenID,
		authClaims: authClaims{
			TokenUse:        canvasGrantUse,
			SessionID:       identity.SessionID,
			UserAuthVersion: identity.UserAuthVersion,
			SessionVersion:  identity.SessionVersion,
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer:    authTokenIssuer,
				Subject:   strconv.Itoa(identity.UserID),
				Audience:  jwt.ClaimStrings{origin},
				ExpiresAt: jwt.NewNumericDate(time.Unix(expiresAt, 0)),
				NotBefore: jwt.NewNumericDate(now.Add(-5 * time.Second)),
				IssuedAt:  jwt.NewNumericDate(now),
				ID:        uuid.NewString(),
			},
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	token.Header["typ"] = canvasGrantType
	signed, err := token.SignedString(authSigningKey(canvasGrantUse))
	if err != nil {
		return CanvasGrant{}, err
	}
	return CanvasGrant{Token: canvasGrantPrefix + signed, UserID: identity.UserID, Origin: origin, ExpiresAt: expiresAt}, nil
}

func IntrospectCanvasGrant(raw string) (CanvasGrant, error) {
	grant, _, err := validateCanvasGrant(raw)
	return grant, err
}

func ResolveCanvasRelayToken(raw string) (*model.Token, error) {
	grant, tokenID, err := validateCanvasGrant(raw)
	if err != nil {
		return nil, err
	}
	if tokenID == 0 {
		return nil, model.ErrTokenNotProvided
	}
	boundToken, err := model.GetTokenByIds(tokenID, grant.UserID)
	if err != nil {
		return nil, err
	}
	if boundToken.Status != common.TokenStatusEnabled ||
		(boundToken.ExpiredTime != -1 && boundToken.ExpiredTime < time.Now().Unix()) {
		return nil, model.ErrTokenInvalid
	}
	// Use the ordinary token validator for current status and balance, including
	// quota held in Redis. Keep the independently checked ID and owner binding.
	token, err := model.ValidateUserToken(boundToken.Key)
	if err != nil {
		return nil, err
	}
	if token.Id != tokenID || token.UserId != grant.UserID {
		return nil, model.ErrTokenInvalid
	}
	return token, nil
}

// CanvasBoardModelToken checks the same bound personal credential and its
// restrictions without requiring ordinary token funds for an earmarked package.
func CanvasBoardModelToken(raw string) (CanvasGrant, *model.Token, error) {
	grant, tokenID, err := validateCanvasGrant(raw)
	if err != nil {
		return grant, nil, err
	}
	if grant.boardTokenID != 0 {
		tokenID = grant.boardTokenID
	}
	if tokenID == 0 {
		return grant, nil, model.ErrTokenNotProvided
	}
	token, err := model.GetTokenByIds(tokenID, grant.UserID)
	if err != nil {
		return grant, nil, err
	}
	if (token.Status != common.TokenStatusEnabled && token.Status != common.TokenStatusExhausted) ||
		(token.ExpiredTime != -1 && token.ExpiredTime < common.GetTimestamp()) {
		return grant, nil, model.ErrTokenInvalid
	}
	return grant, token, nil
}

func validateCanvasGrant(raw string) (CanvasGrant, int, error) {
	origin := CanvasOrigin()
	if origin == "" {
		return CanvasGrant{}, 0, ErrCanvasUnavailable
	}
	signed, ok := strings.CutPrefix(raw, canvasGrantPrefix)
	if !ok {
		return CanvasGrant{}, 0, ErrAuthTokenInvalid
	}
	claims := &canvasGrantClaims{}
	token, err := jwt.ParseWithClaims(signed, claims, func(token *jwt.Token) (any, error) {
		if token.Header["typ"] != canvasGrantType {
			return nil, ErrAuthTokenInvalid
		}
		return authSigningKey(canvasGrantUse), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithIssuer(authTokenIssuer),
		jwt.WithAudience(origin), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithStrictDecoding())
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return CanvasGrant{}, 0, ErrAuthTokenExpired
		}
		return CanvasGrant{}, 0, ErrAuthTokenInvalid
	}
	userID, err := strconv.Atoi(claims.Subject)
	if err != nil || !token.Valid || userID <= 0 || claims.TokenUse != canvasGrantUse || claims.TokenID < 0 ||
		len(claims.Audience) != 1 || claims.ID == "" || claims.IssuedAt == nil || claims.NotBefore == nil || claims.BoardTokenID < 0 ||
		claims.ExpiresAt.Sub(claims.IssuedAt.Time) > canvasGrantTTL ||
		claims.SessionID == "" || claims.UserAuthVersion <= 0 || claims.SessionVersion <= 0 {
		return CanvasGrant{}, 0, ErrAuthTokenInvalid
	}
	if _, _, err := ValidateLoginSession(AuthIdentity{
		UserID: userID, SessionID: claims.SessionID, UserAuthVersion: claims.UserAuthVersion, SessionVersion: claims.SessionVersion,
	}); err != nil {
		return CanvasGrant{}, 0, err
	}
	return CanvasGrant{UserID: userID, Origin: origin, ExpiresAt: claims.ExpiresAt.Unix(), SessionID: claims.SessionID, boardTokenID: claims.BoardTokenID}, claims.TokenID, nil
}
