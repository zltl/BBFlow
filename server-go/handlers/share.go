package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"bbflow-server/db"
	"bbflow-server/logging"
	"bbflow-server/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

var (
	reSharePathToken  = regexp.MustCompile(`(?i)/share/(?:html|view)/([a-f0-9]{16,64})`)
	reShareQueryToken = regexp.MustCompile(`(?i)[?&]token=([a-f0-9]{16,64})`)
	reSharePureToken  = regexp.MustCompile(`(?i)^[a-f0-9]{16,64}$`)
	reShareTextToken  = regexp.MustCompile(`(?i)(?:^|[^a-f0-9])([a-f0-9]{32})(?:$|[^a-f0-9])`)
)

// ExtractShareToken extracts a share token from an HTTP URL, miniapp path, raw token, or mixed share text.
func ExtractShareToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if m := reSharePathToken.FindStringSubmatch(trimmed); len(m) > 1 {
		return strings.ToLower(m[1])
	}
	if m := reShareQueryToken.FindStringSubmatch(trimmed); len(m) > 1 {
		return strings.ToLower(m[1])
	}
	if reSharePureToken.MatchString(trimmed) {
		return strings.ToLower(trimmed)
	}
	if m := reShareTextToken.FindStringSubmatch(trimmed); len(m) > 1 {
		return strings.ToLower(m[1])
	}
	return ""
}

type GenerateTokenRequest struct {
	TimeRange       string `json:"timeRange"`
	ShareFutureData *bool  `json:"shareFutureData"`
	ProfileID       *int   `json:"profileId"`
	ProfileIDAlt    *int   `json:"profile_id"`
	Remark          string `json:"remark"`
	Note            string `json:"note"`
}

func (r GenerateTokenRequest) requestedProfileID(c *gin.Context) int {
	if r.ProfileID != nil && *r.ProfileID > 0 {
		return *r.ProfileID
	}
	if r.ProfileIDAlt != nil && *r.ProfileIDAlt > 0 {
		return *r.ProfileIDAlt
	}
	return QueryProfileIDParam(c)
}

func GenerateShareToken(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req GenerateTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误"})
		return
	}

	timeRange := strings.TrimSpace(req.TimeRange)
	if timeRange == "" {
		timeRange = "30"
	}
	shareFutureData := true
	if req.ShareFutureData != nil {
		shareFutureData = *req.ShareFutureData
	}
	remarkRaw := strings.TrimSpace(req.Remark)
	if remarkRaw == "" {
		remarkRaw = strings.TrimSpace(req.Note)
	}
	remark := truncateProfileText(remarkRaw, 50)

	ctx := context.Background()
	profile, err := ResolveProfileAccess(ctx, openid, req.requestedProfileID(c), false)
	if err != nil {
		writeProfileAccessError(c, err)
		return
	}

	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		log.Error("failed to generate random token", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate token"})
		return
	}
	token := hex.EncodeToString(tokenBytes)

	_, err = db.Pool.Exec(ctx,
		`INSERT INTO share_tokens (token, user_id, profile_id, time_range, share_future_data, expires_at, remark)
		 VALUES ($1, $2, $3, $4, $5, NULL, $6)`,
		token, openid, profile.ID, timeRange, shareFutureData, remark)
	if err != nil {
		log.Error("failed to generate share token", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate token"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"token":             token,
		"profile_id":        profile.ID,
		"profile_name":      profile.DisplayName,
		"remark":            remark,
		"share_future_data": shareFutureData,
		"never_expires":     true,
		"expiration":        "",
	})
}

type ShareInfo struct {
	UserID          string     `json:"user_id"`
	ProfileID       *int       `json:"profile_id"`
	TimeRange       string     `json:"time_range"`
	ShareFutureData bool       `json:"share_future_data"`
	ExpiresAt       *time.Time `json:"expires_at"`
	CreatedAt       time.Time  `json:"created_at"`
	Remark          string     `json:"remark"`
}

type ShareProfileInfo struct {
	ID            int    `json:"id"`
	DisplayName   string `json:"display_name"`
	Relation      string `json:"relation"`
	TargetSysHigh int    `json:"target_sys_high"`
	TargetDiaHigh int    `json:"target_dia_high"`
	TargetSysLow  int    `json:"target_sys_low"`
	TargetDiaLow  int    `json:"target_dia_low"`
}

type ShareRecord struct {
	Systolic       int       `json:"systolic"`
	Diastolic      int       `json:"diastolic"`
	HeartRate      *int      `json:"heart_rate"`
	MeasuredAt     time.Time `json:"measured_at"`
	MeasuredAtText string    `json:"measured_at_text"`
	PeriodLabel    string    `json:"period_label"`
	Tags           []string  `json:"tags"`
	Note           string    `json:"note"`
	Arm            string    `json:"arm"`
}

type Owner struct {
	Nickname  *string `json:"nickname"`
	AvatarURL *string `json:"avatar_url"`
}

type ShareSummary struct {
	Count            int `json:"count"`
	AvgSys           int `json:"avg_sys"`
	AvgDia           int `json:"avg_dia"`
	AvgHR            int `json:"avg_hr"`
	HasHR            bool `json:"has_hr"`
	AvgPulsePressure int `json:"avg_pulse_pressure"`
	MorningAvgSys    int `json:"morning_avg_sys"`
	MorningAvgDia    int `json:"morning_avg_dia"`
	MorningCount     int `json:"morning_count"`
	EveningAvgSys    int `json:"evening_avg_sys"`
	EveningAvgDia    int `json:"evening_avg_dia"`
	EveningCount     int `json:"evening_count"`
	NormalRate       int `json:"normal_rate"`
	TargetRate       int `json:"target_rate"`
	AbnormalCount    int `json:"abnormal_count"`
	HypotensionCount int `json:"hypotension_count"`
	CriticalCount    int `json:"critical_count"`
}

type ShareMedication struct {
	Name          string   `json:"name"`
	BrandName     string   `json:"brand_name"`
	Dosage        string   `json:"dosage"`
	Frequency     string   `json:"frequency"`
	ScheduleTimes []string `json:"schedule_times"`
	TakenCount    int      `json:"taken_count"`
	ExpectedCount int      `json:"expected_count"`
	AdherenceRate float64  `json:"adherence_rate"`
}

type shareBundle struct {
	Owner       Owner
	Profile     ShareProfileInfo
	Records     []ShareRecord
	Summary     ShareSummary
	Medications []ShareMedication
	Meta        map[string]interface{}
}

func getShareData(token string, page, pageSize int) (*shareBundle, error) {
	ctx := context.Background()
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 500 {
		pageSize = 500
	}

	var shareInfo ShareInfo
	var isRevoked bool
	err := db.Pool.QueryRow(ctx,
		`SELECT user_id, profile_id, time_range, share_future_data, expires_at, created_at,
		        COALESCE(is_revoked, false), COALESCE(remark, '')
		 FROM share_tokens WHERE token = $1`, token).Scan(
		&shareInfo.UserID, &shareInfo.ProfileID, &shareInfo.TimeRange, &shareInfo.ShareFutureData,
		&shareInfo.ExpiresAt, &shareInfo.CreatedAt, &isRevoked, &shareInfo.Remark)
	if err != nil {
		return nil, fmt.Errorf("invalid token")
	}
	if isRevoked {
		return nil, fmt.Errorf("token revoked")
	}

	// Update access stats
	_, _ = db.Pool.Exec(ctx,
		`UPDATE share_tokens SET access_count = COALESCE(access_count, 0) + 1, last_accessed_at = NOW() WHERE token = $1`,
		token)

	// Load profile info (default targets fallback)
	profileInfo := ShareProfileInfo{
		DisplayName:   "本人",
		Relation:      "self",
		TargetSysHigh: 135,
		TargetDiaHigh: 85,
		TargetSysLow:  90,
		TargetDiaLow:  60,
	}
	profileOwnerOpenID := shareInfo.UserID
	if shareInfo.ProfileID != nil && *shareInfo.ProfileID > 0 {
		var pOwner string
		pErr := db.Pool.QueryRow(ctx, `
			SELECT id, owner_openid, display_name, relation, target_sys_high, target_dia_high, target_sys_low, target_dia_low
			FROM health_profiles WHERE id = $1
		`, *shareInfo.ProfileID).Scan(
			&profileInfo.ID, &pOwner, &profileInfo.DisplayName, &profileInfo.Relation,
			&profileInfo.TargetSysHigh, &profileInfo.TargetDiaHigh, &profileInfo.TargetSysLow, &profileInfo.TargetDiaLow,
		)
		if pErr == nil && pOwner != "" {
			profileOwnerOpenID = pOwner
		}
	}

	var owner Owner
	_ = db.Pool.QueryRow(ctx, `SELECT nickname, avatar_url FROM users WHERE openid = $1`,
		profileOwnerOpenID).Scan(&owner.Nickname, &owner.AvatarURL)
	if profileInfo.ID == 0 && owner.Nickname != nil && strings.TrimSpace(*owner.Nickname) != "" {
		profileInfo.DisplayName = strings.TrimSpace(*owner.Nickname)
	}

	// Build records query (prefer profile_id, fall back to legacy user_id)
	var query string
	var args []interface{}
	if shareInfo.ProfileID != nil && *shareInfo.ProfileID > 0 {
		query = `SELECT systolic, diastolic, heart_rate, measured_at, COALESCE(tags, '[]'), COALESCE(note, ''), COALESCE(arm, 'unknown')
				 FROM bp_records WHERE profile_id = $1`
		args = []interface{}{*shareInfo.ProfileID}
	} else {
		query = `SELECT systolic, diastolic, heart_rate, measured_at, COALESCE(tags, '[]'), COALESCE(note, ''), COALESCE(arm, 'unknown')
				 FROM bp_records WHERE user_id = $1`
		args = []interface{}{shareInfo.UserID}
	}
	argIdx := 2

	adherenceDays := 30
	if shareInfo.TimeRange != "all" {
		days, _ := strconv.Atoi(shareInfo.TimeRange)
		if days > 0 {
			adherenceDays = days
			if adherenceDays > 365 {
				adherenceDays = 365
			}
			startDate := utils.NowCST().AddDate(0, 0, -days)
			query += fmt.Sprintf(" AND measured_at >= $%d", argIdx)
			args = append(args, startDate)
			argIdx++
		}
	}

	if !shareInfo.ShareFutureData {
		query += fmt.Sprintf(" AND measured_at <= $%d", argIdx)
		args = append(args, shareInfo.CreatedAt)
		argIdx++
	}

	query += " ORDER BY measured_at DESC"
	query += fmt.Sprintf(" LIMIT $%d OFFSET $%d", argIdx, argIdx+1)
	args = append(args, pageSize, (page-1)*pageSize)

	rows, err := db.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	records := make([]ShareRecord, 0)
	for rows.Next() {
		var r ShareRecord
		var rawTags string
		if err := rows.Scan(&r.Systolic, &r.Diastolic, &r.HeartRate, &r.MeasuredAt, &rawTags, &r.Note, &r.Arm); err != nil {
			return nil, err
		}
		cstTime := utils.ToCST(r.MeasuredAt)
		r.MeasuredAt = cstTime
		r.MeasuredAtText = cstTime.Format("2006-01-02 15:04")
		r.PeriodLabel = getPeriodLabelCN(cstTime)
		r.Tags = parseTagsJSON(rawTags)
		records = append(records, r)
	}

	// Fetch active medications + adherence
	medications := make([]ShareMedication, 0)
	pid := 0
	if shareInfo.ProfileID != nil && *shareInfo.ProfileID > 0 {
		pid = *shareInfo.ProfileID
	}
	if adhItems, adhErr := queryProfileMedicationAdherence(ctx, pid, shareInfo.UserID, adherenceDays); adhErr == nil {
		schedMap := make(map[int][]string)
		if len(adhItems) > 0 {
			var schedQuery string
			var schedArg interface{}
			if pid > 0 {
				schedQuery = `SELECT id, COALESCE(schedule_times, ''), COALESCE(reminder_time, '') FROM medications WHERE profile_id = $1 AND is_active = TRUE`
				schedArg = pid
			} else {
				schedQuery = `SELECT id, COALESCE(schedule_times, ''), COALESCE(reminder_time, '') FROM medications WHERE user_id = $1 AND is_active = TRUE`
				schedArg = shareInfo.UserID
			}
			if sRows, sErr := db.Pool.Query(ctx, schedQuery, schedArg); sErr == nil {
				for sRows.Next() {
					var mid int
					var sJSON, rTime string
					if err := sRows.Scan(&mid, &sJSON, &rTime); err == nil {
						schedMap[mid] = parseScheduleTimes(sJSON, rTime)
					}
				}
				sRows.Close()
			}
		}
		for _, a := range adhItems {
			slots := schedMap[a.MedicationID]
			if len(slots) == 0 {
				slots = []string{"08:00"}
			}
			medications = append(medications, ShareMedication{
				Name:          a.Name,
				BrandName:     a.BrandName,
				Dosage:        a.Dosage,
				Frequency:     a.Frequency,
				ScheduleTimes: slots,
				TakenCount:    a.TakenCount,
				ExpectedCount: a.ExpectedCount,
				AdherenceRate: a.Rate,
			})
		}
	}

	summary := computeShareSummary(records, profileInfo)
	meta := map[string]interface{}{
		"timeRange":       shareInfo.TimeRange,
		"shareFutureData": shareInfo.ShareFutureData,
		"neverExpires":    true,
		"expiresAt":       "",
		"expiresAtText":   "长期有效",
		"page":            page,
		"pageSize":        pageSize,
		"hasMore":         len(records) == pageSize,
	}

	return &shareBundle{
		Owner:       owner,
		Profile:     profileInfo,
		Records:     records,
		Summary:     summary,
		Medications: medications,
		Meta:        meta,
	}, nil
}

// PreviewShareToken validates a share token without incrementing access_count or exposing private records.
func PreviewShareToken(c *gin.Context) {
	rawToken := strings.TrimSpace(c.Param("token"))
	token := ExtractShareToken(rawToken)
	if token == "" {
		token = rawToken
	}
	if token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "分享链接无效"})
		return
	}

	ctx := context.Background()
	var profileID *int
	var shareUserID, timeRange string
	var shareFutureData, isRevoked bool
	var createdAt time.Time
	err := db.Pool.QueryRow(ctx,
		`SELECT user_id, profile_id, time_range, share_future_data, created_at, COALESCE(is_revoked, false)
		 FROM share_tokens WHERE token = $1`,
		token).Scan(&shareUserID, &profileID, &timeRange, &shareFutureData, &createdAt, &isRevoked)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "分享链接无效，请核对后重试"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "解析分享链接失败"})
		}
		return
	}
	if isRevoked {
		c.JSON(http.StatusGone, gin.H{"error": "该分享链接已被取消"})
		return
	}

	profileName := "本人"
	ownerOpenID := shareUserID
	resolvedProfileID := 0
	if profileID != nil && *profileID > 0 {
		resolvedProfileID = *profileID
		var pName, pOwner string
		if pErr := db.Pool.QueryRow(ctx,
			`SELECT display_name, owner_openid FROM health_profiles WHERE id = $1`,
			*profileID).Scan(&pName, &pOwner); pErr == nil {
			profileName = pName
			if pOwner != "" {
				ownerOpenID = pOwner
			}
		}
	}

	var ownerNickname string
	_ = db.Pool.QueryRow(ctx, `SELECT COALESCE(nickname, '') FROM users WHERE openid = $1`, ownerOpenID).Scan(&ownerNickname)
	suggestedName := resolveCaredDisplayName(profileName, ownerNickname, "")

	c.JSON(http.StatusOK, gin.H{
		"token":             token,
		"profile_id":        resolvedProfileID,
		"profile_name":      profileName,
		"owner_nickname":    ownerNickname,
		"suggested_name":    suggestedName,
		"share_future_data": shareFutureData,
		"time_range":        timeRange,
		"created_at":        utils.ToCST(createdAt),
	})
}

// ImportShareToken imports a family member's real-time share link into care_bindings with an optional remark.
func ImportShareToken(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req struct {
		Input  string `json:"input"`
		Link   string `json:"link"`
		Token  string `json:"token"`
		Remark string `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误"})
		return
	}

	rawInput := strings.TrimSpace(req.Token)
	if rawInput == "" {
		rawInput = strings.TrimSpace(req.Link)
	}
	if rawInput == "" {
		rawInput = strings.TrimSpace(req.Input)
	}
	token := ExtractShareToken(rawInput)
	if token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未识别到有效的分享链接，请重新复制或粘贴"})
		return
	}
	remark := truncateProfileText(strings.TrimSpace(req.Remark), 20)

	ctx := context.Background()
	var shareUserID string
	var profileID *int
	var shareFutureData, isRevoked bool
	err := db.Pool.QueryRow(ctx,
		`SELECT user_id, profile_id, share_future_data, COALESCE(is_revoked, false)
		 FROM share_tokens WHERE token = $1`,
		token).Scan(&shareUserID, &profileID, &shareFutureData, &isRevoked)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "分享链接无效，请核对后重试"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "解析分享链接失败"})
		}
		return
	}
	if isRevoked {
		c.JSON(http.StatusGone, gin.H{"error": "该分享链接已被分享者取消"})
		return
	}
	if !shareFutureData {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该链接未开启实时同步，仅支持网页快照查看，请让家人开启「实时同步后续新数据」后重新生成"})
		return
	}

	pid := 0
	if profileID != nil && *profileID > 0 {
		pid = *profileID
	} else {
		defaultID, defErr := EnsureDefaultProfile(ctx, shareUserID)
		if defErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "关联分享档案失败"})
			return
		}
		pid = defaultID
		_, _ = db.Pool.Exec(ctx, `UPDATE share_tokens SET profile_id = $1 WHERE token = $2 AND profile_id IS NULL`, pid, token)
	}

	profile, pErr := getProfileByID(ctx, pid)
	if pErr != nil {
		if errors.Is(pErr, ErrProfileNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "分享对应的健康档案不存在"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询健康档案失败"})
		}
		return
	}

	if profile.OwnerOpenID == openid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "这是您自己的档案，无需导入"})
		return
	}

	if shareUserID != profile.OwnerOpenID {
		var creatorRole string
		roleErr := db.Pool.QueryRow(ctx,
			`SELECT role FROM care_bindings WHERE profile_id = $1 AND caregiver_openid = $2`,
			pid, shareUserID).Scan(&creatorRole)
		if roleErr != nil || creatorRole != "manager" {
			c.JSON(http.StatusForbidden, gin.H{"error": "该分享链接无权用于导入家人档案"})
			return
		}
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "导入失败，请稍后重试"})
		return
	}
	defer tx.Rollback(ctx)

	var bindingID int
	var existingRole, existingShareToken, savedRemark string
	err = tx.QueryRow(ctx,
		`SELECT id, role, COALESCE(share_token, ''), COALESCE(remark, '')
		 FROM care_bindings
		 WHERE profile_id = $1 AND caregiver_openid = $2
		 FOR UPDATE`,
		pid, openid).Scan(&bindingID, &existingRole, &existingShareToken, &savedRemark)

	finalRole := "viewer"
	finalShareToken := token
	if errors.Is(err, pgx.ErrNoRows) {
		savedRemark = remark
		err = tx.QueryRow(ctx,
			`INSERT INTO care_bindings (profile_id, caregiver_openid, role, remark, share_token)
			 VALUES ($1, $2, 'viewer', $3, $4)
			 RETURNING id`,
			pid, openid, remark, token).Scan(&bindingID)
		if err != nil {
			log.Error("failed to insert care_binding via share import", "profile_id", pid, "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "导入家人数据失败"})
			return
		}
	} else if err != nil {
		log.Error("failed to query existing care_binding", "profile_id", pid, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "导入家人数据失败"})
		return
	} else {
		if existingRole == "manager" && existingShareToken == "" {
			finalRole = "manager"
			finalShareToken = ""
			if remark != "" {
				savedRemark = remark
				if _, uErr := tx.Exec(ctx, `UPDATE care_bindings SET remark = $1 WHERE id = $2`, remark, bindingID); uErr != nil {
					c.JSON(http.StatusInternalServerError, gin.H{"error": "更新家人备注失败"})
					return
				}
			}
		} else {
			finalRole = existingRole
			if finalRole == "" {
				finalRole = "viewer"
			}
			if remark != "" {
				savedRemark = remark
				_, err = tx.Exec(ctx,
					`UPDATE care_bindings SET share_token = $1, remark = $2 WHERE id = $3`,
					token, remark, bindingID)
			} else {
				_, err = tx.Exec(ctx,
					`UPDATE care_bindings SET share_token = $1 WHERE id = $2`,
					token, bindingID)
			}
			if err != nil {
				log.Error("failed to update care_binding via share import", "binding_id", bindingID, "error", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "导入家人数据失败"})
				return
			}
		}
	}

	_, _ = tx.Exec(ctx,
		`UPDATE share_tokens SET access_count = COALESCE(access_count, 0) + 1, last_accessed_at = NOW() WHERE token = $1`,
		token)

	if err := tx.Commit(ctx); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "导入提交失败"})
		return
	}

	var ownerNickname string
	_ = db.Pool.QueryRow(ctx, `SELECT COALESCE(nickname, '') FROM users WHERE openid = $1`, profile.OwnerOpenID).Scan(&ownerNickname)
	profile.Role = finalRole
	bID := bindingID
	profile.BindingID = &bID
	profile.OriginDisplayName = profile.DisplayName
	profile.Remark = savedRemark
	profile.DisplayName = resolveCaredDisplayName(profile.OriginDisplayName, ownerNickname, savedRemark)
	if finalShareToken != "" {
		profile.Source = "share_link"
	} else {
		profile.Source = "care_code"
	}

	c.JSON(http.StatusOK, gin.H{
		"message":    "家人数据已导入，可随时实时查看",
		"binding_id": bindingID,
		"profile":    profile,
	})
}

func ViewShareData(c *gin.Context) {
	token := c.Param("token")
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("pageSize", "50"))

	_, _ = db.Pool.Exec(context.Background(),
		`INSERT INTO share_access_logs (token, accessor_ip, user_agent) VALUES ($1, $2, $3)`,
		token, c.ClientIP(), c.Request.UserAgent())

	bundle, err := getShareData(token, page, pageSize)
	if err != nil {
		switch err.Error() {
		case "invalid token":
			c.JSON(http.StatusNotFound, gin.H{"error": "分享链接无效"})
		case "token revoked":
			c.JSON(http.StatusGone, gin.H{"error": "分享链接已被取消"})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "加载分享数据失败"})
		}
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"owner":       bundle.Owner,
		"profile":     bundle.Profile,
		"records":     bundle.Records,
		"summary":     bundle.Summary,
		"medications": bundle.Medications,
		"meta":        bundle.Meta,
	})
}

func ViewShareHTML(c *gin.Context) {
	token := c.Param("token")

	_, _ = db.Pool.Exec(context.Background(),
		`INSERT INTO share_access_logs (token, accessor_ip, user_agent) VALUES ($1, $2, $3)`,
		token, c.ClientIP(), c.Request.UserAgent())

	bundle, err := getShareData(token, 1, 200)
	if err != nil {
		c.Header("Content-Type", "text/html; charset=utf-8")
		switch err.Error() {
		case "invalid token":
			c.String(http.StatusNotFound, "<!DOCTYPE html><html lang=\"zh-CN\"><meta charset=\"UTF-8\"><body><h1>无效的分享链接</h1></body></html>")
		case "token revoked":
			c.String(http.StatusGone, "<!DOCTYPE html><html lang=\"zh-CN\"><meta charset=\"UTF-8\"><body><h1>分享链接已被取消</h1></body></html>")
		default:
			c.String(http.StatusInternalServerError, "<!DOCTYPE html><html lang=\"zh-CN\"><meta charset=\"UTF-8\"><body><h1>无法加载分享数据</h1></body></html>")
		}
		return
	}

	page := renderShareReportHTML(bundle)
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.String(http.StatusOK, page)
}

func renderShareReportHTML(bundle *shareBundle) string {
	displayName := strings.TrimSpace(bundle.Profile.DisplayName)
	if displayName == "" || displayName == "本人" {
		if bundle.Owner.Nickname != nil && strings.TrimSpace(*bundle.Owner.Nickname) != "" {
			displayName = strings.TrimSpace(*bundle.Owner.Nickname)
		} else {
			displayName = "本人"
		}
	}
	escapedName := html.EscapeString(displayName)

	expiresRaw := strings.TrimSpace(fmt.Sprint(bundle.Meta["expiresAtText"]))
	validityText := "长期有效（分享者可随时取消）"
	if expiresRaw != "" && expiresRaw != "<nil>" && expiresRaw != "长期有效" {
		validityText = "链接有效期至：" + html.EscapeString(expiresRaw)
	}
	generatedAt := utils.NowCST().Format("2006-01-02 15:04")

	s := bundle.Summary
	p := bundle.Profile

	avgBPText := "--/--"
	if s.Count > 0 {
		avgBPText = fmt.Sprintf("%d/%d", s.AvgSys, s.AvgDia)
	}
	morningText := "--"
	if s.MorningCount > 0 {
		morningText = fmt.Sprintf("%d/%d", s.MorningAvgSys, s.MorningAvgDia)
	}
	eveningText := "--"
	if s.EveningCount > 0 {
		eveningText = fmt.Sprintf("%d/%d", s.EveningAvgSys, s.EveningAvgDia)
	}
	hrText := "--"
	if s.HasHR {
		hrText = fmt.Sprintf("%d bpm", s.AvgHR)
	}
	ppText := "--"
	if s.Count > 0 {
		ppText = fmt.Sprintf("%d mmHg", s.AvgPulsePressure)
	}

	alertBanner := ""
	if s.CriticalCount > 0 || s.HypotensionCount > 0 {
		parts := make([]string, 0, 2)
		if s.CriticalCount > 0 {
			parts = append(parts, fmt.Sprintf("危急偏高（≥180/110）<strong>%d</strong> 次", s.CriticalCount))
		}
		if s.HypotensionCount > 0 {
			parts = append(parts, fmt.Sprintf("低血压预警（<%d/%d）<strong>%d</strong> 次", p.TargetSysLow, p.TargetDiaLow, s.HypotensionCount))
		}
		alertBanner = fmt.Sprintf(`<div class="alert-banner">重点异常提醒：%s，复诊时请优先向医生说明。</div>`, strings.Join(parts, "；"))
	}

	bpSVG := buildBPTrendSVG(bundle.Records, p)
	hrSVG := buildHRTrendSVG(bundle.Records)
	hrSection := ""
	if hrSVG != "" {
		hrSection = fmt.Sprintf(`<div class="card"><div class="section-title">心率变化趋势</div>%s</div>`, hrSVG)
	}

	medsSection := buildMedicationsHTML(bundle.Medications)
	recordsHTML := buildRecordsHTML(bundle.Records, p)
	if len(bundle.Records) == 0 {
		recordsHTML = `<div class="empty">暂无符合条件的血压记录</div>`
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <title>%s的血压复诊报告 - 安压宝</title>
  <style>
    * { box-sizing: border-box; }
    body { font-family: -apple-system, BlinkMacSystemFont, "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", sans-serif; background: #f5f7fa; margin: 0; padding: 16px; color: #1f2937; line-height: 1.5; }
    .container { max-width: 720px; margin: 0 auto; }
    .header { background: #fff; padding: 20px; border-radius: 14px; margin-bottom: 14px; box-shadow: 0 2px 10px rgba(0,0,0,0.04); display: flex; justify-content: space-between; align-items: flex-start; gap: 12px; flex-wrap: wrap; }
    .header h1 { margin: 0 0 6px; font-size: 20px; color: #111827; }
    .target-pill { display: inline-block; background: #eff6ff; color: #1d4ed8; font-size: 13px; padding: 4px 10px; border-radius: 999px; font-weight: 600; margin-bottom: 6px; }
    .meta { font-size: 12px; color: #6b7280; }
    .print-btn { background: #1677ff; color: #fff; border: none; border-radius: 8px; padding: 8px 14px; font-size: 13px; font-weight: 600; cursor: pointer; }
    .disclaimer { background: #fffbeb; color: #92400e; border: 1px solid #fde68a; border-radius: 10px; padding: 10px 12px; font-size: 12px; margin-bottom: 14px; }
    .alert-banner { background: #faf5ff; color: #6b21a8; border: 1px solid #d8b4fe; border-radius: 10px; padding: 10px 12px; font-size: 13px; margin-bottom: 14px; }
    .summary-grid { display: grid; grid-template-columns: repeat(3, 1fr); gap: 10px; margin-bottom: 14px; }
    .summary-card { background: #fff; border-radius: 12px; padding: 12px; box-shadow: 0 1px 4px rgba(0,0,0,0.04); }
    .summary-value { font-size: 20px; font-weight: 700; color: #111827; }
    .summary-value.blue { color: #1677ff; }
    .summary-value.green { color: #389e0d; }
    .summary-value.purple { color: #722ed1; }
    .summary-label { margin-top: 2px; font-size: 12px; color: #6b7280; }
    .card { background: #fff; border-radius: 14px; padding: 16px; margin-bottom: 14px; box-shadow: 0 2px 8px rgba(0,0,0,0.04); break-inside: avoid; }
    .section-title { font-size: 16px; font-weight: 700; color: #111827; margin-bottom: 12px; }
    .med-table { width: 100%%; border-collapse: collapse; font-size: 13px; }
    .med-table th, .med-table td { text-align: left; padding: 8px 6px; border-bottom: 1px solid #f0f0f0; }
    .med-table th { color: #6b7280; font-weight: 600; background: #fafafa; }
    .date-group { margin-bottom: 16px; }
    .date-header { font-size: 14px; font-weight: 600; color: #4b5563; margin-bottom: 8px; padding-left: 4px; }
    .record-card { background: #fff; border-radius: 12px; padding: 12px 16px; margin-bottom: 8px; box-shadow: 0 1px 3px rgba(0,0,0,0.04); break-inside: avoid; }
    .record-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
    .record-left { min-width: 64px; }
    .record-time { font-size: 16px; font-weight: 700; color: #111827; }
    .record-period { font-size: 12px; color: #4b5563; background: #f3f4f6; padding: 1px 6px; border-radius: 4px; display: inline-block; margin-top: 2px; }
    .bp-value { font-size: 24px; font-weight: 700; color: #111827; }
    .bp-value.hypo { color: #722ed1; }
    .bp-value.crit { color: #cf1322; }
    .record-right { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; justify-content: flex-end; }
    .bp-tag { font-size: 12px; padding: 2px 8px; border-radius: 999px; font-weight: 600; }
    .bp-tag.level3 { color: #cf1322; background: #fff1f0; }
    .bp-tag.level2 { color: #fa541c; background: #fff2e8; }
    .bp-tag.level1 { color: #d48806; background: #fffbe6; }
    .bp-tag.normal-high { color: #1677ff; background: #e6f4ff; }
    .bp-tag.normal { color: #389e0d; background: #f6ffed; }
    .bp-tag.hypo { color: #722ed1; background: #f9f0ff; }
    .hr-value { font-size: 14px; font-weight: 600; color: #374151; }
    .record-extra { margin-top: 6px; display: flex; flex-wrap: wrap; gap: 6px; align-items: center; font-size: 12px; color: #6b7280; }
    .tag-pill { background: #f3f4f6; color: #374151; padding: 1px 8px; border-radius: 999px; }
    .empty { text-align: center; color: #9ca3af; padding: 28px 12px; font-size: 14px; }
    .footer { text-align: center; margin-top: 24px; color: #9ca3af; font-size: 12px; }
    @media (max-width: 520px) {
      .summary-grid { grid-template-columns: repeat(2, 1fr); }
    }
    @media print {
      body { background: #fff; padding: 0; }
      .print-btn { display: none !important; }
      .container { max-width: 100%%; }
      .header, .card, .summary-card, .record-card { box-shadow: none; border: 1px solid #e5e7eb; }
    }
  </style>
</head>
<body>
  <div class="container">
    <div class="header">
      <div>
        <h1>%s · 血压与用药复诊报告</h1>
        <div class="target-pill">控压目标 &lt;%d/%d mmHg · 安全下限 ≥%d/%d mmHg</div>
        <div class="meta">生成时间：%s（北京时间） · %s</div>
      </div>
      <button class="print-btn" onclick="window.print()">打印 / 存为PDF</button>
    </div>
    <div class="disclaimer">本报告由用户通过「安压宝」公益工具主动分享，数据按北京时间统计，仅供门诊参考，不构成医疗诊断。</div>
    %s
    <div class="summary-grid">
      <div class="summary-card"><div class="summary-value blue">%s</div><div class="summary-label">平均血压 (共%d次)</div></div>
      <div class="summary-card"><div class="summary-value green">%d%%</div><div class="summary-label">目标达标率</div></div>
      <div class="summary-card"><div class="summary-value">%s</div><div class="summary-label">清晨平均 (5-11点)</div></div>
      <div class="summary-card"><div class="summary-value">%s</div><div class="summary-label">晚间平均 (18-24点)</div></div>
      <div class="summary-card"><div class="summary-value">%s</div><div class="summary-label">平均心率 · 脉压 %s</div></div>
      <div class="summary-card"><div class="summary-value purple">%d / %d</div><div class="summary-label">偏高 / 偏低次数</div></div>
    </div>
    <div class="card">
      <div class="section-title">血压变化趋势（纯矢量图，离线可用）</div>
      %s
    </div>
    %s
    %s
    <div class="card">
      <div class="section-title">详细测量记录（共 %d 条）</div>
      %s
    </div>
    <div class="footer"><p>由公益血压记录工具「安压宝」生成 · 祝您与家人健康</p></div>
  </div>
</body>
</html>`,
		escapedName, escapedName,
		p.TargetSysHigh, p.TargetDiaHigh, p.TargetSysLow, p.TargetDiaLow,
		generatedAt, validityText,
		alertBanner,
		avgBPText, s.Count,
		s.TargetRate,
		morningText,
		eveningText,
		hrText, ppText,
		s.AbnormalCount, s.HypotensionCount,
		bpSVG,
		hrSection,
		medsSection,
		len(bundle.Records),
		recordsHTML,
	)
}

func computeShareSummary(records []ShareRecord, profile ShareProfileInfo) ShareSummary {
	s := ShareSummary{Count: len(records)}
	if len(records) == 0 {
		return s
	}
	tSysHigh := profile.TargetSysHigh
	if tSysHigh <= 0 {
		tSysHigh = 135
	}
	tDiaHigh := profile.TargetDiaHigh
	if tDiaHigh <= 0 {
		tDiaHigh = 85
	}
	tSysLow := profile.TargetSysLow
	if tSysLow <= 0 {
		tSysLow = 90
	}
	tDiaLow := profile.TargetDiaLow
	if tDiaLow <= 0 {
		tDiaLow = 60
	}

	var sumSys, sumDia, sumHR, hrCount int
	var mSys, mDia, mCount, eSys, eDia, eCount int
	inTarget := 0

	for _, r := range records {
		sumSys += r.Systolic
		sumDia += r.Diastolic
		if r.HeartRate != nil && *r.HeartRate > 0 {
			sumHR += *r.HeartRate
			hrCount++
		}

		h := utils.ToCST(r.MeasuredAt).Hour()
		if h >= 5 && h < 11 {
			mSys += r.Systolic
			mDia += r.Diastolic
			mCount++
		} else if h >= 18 && h < 24 {
			eSys += r.Systolic
			eDia += r.Diastolic
			eCount++
		}

		isCrit := r.Systolic >= 180 || r.Diastolic >= 110
		isHypo := r.Systolic < tSysLow || r.Diastolic < tDiaLow
		isHigh := r.Systolic >= tSysHigh || r.Diastolic >= tDiaHigh

		if isCrit {
			s.CriticalCount++
		}
		if isHypo {
			s.HypotensionCount++
		}
		if isHigh {
			s.AbnormalCount++
		}
		if !isHigh && !isHypo {
			inTarget++
		}
	}

	n := len(records)
	s.AvgSys = int(math.Round(float64(sumSys) / float64(n)))
	s.AvgDia = int(math.Round(float64(sumDia) / float64(n)))
	s.AvgPulsePressure = s.AvgSys - s.AvgDia
	if hrCount > 0 {
		s.HasHR = true
		s.AvgHR = int(math.Round(float64(sumHR) / float64(hrCount)))
	}
	if mCount > 0 {
		s.MorningCount = mCount
		s.MorningAvgSys = int(math.Round(float64(mSys) / float64(mCount)))
		s.MorningAvgDia = int(math.Round(float64(mDia) / float64(mCount)))
	}
	if eCount > 0 {
		s.EveningCount = eCount
		s.EveningAvgSys = int(math.Round(float64(eSys) / float64(eCount)))
		s.EveningAvgDia = int(math.Round(float64(eDia) / float64(eCount)))
	}
	rate := int(math.Round(float64(inTarget) * 100 / float64(n)))
	s.TargetRate = rate
	s.NormalRate = rate
	return s
}

func getBPLevelForProfile(sys, dia int, profile ShareProfileInfo) (string, string) {
	tSysHigh := profile.TargetSysHigh
	if tSysHigh <= 0 {
		tSysHigh = 135
	}
	tDiaHigh := profile.TargetDiaHigh
	if tDiaHigh <= 0 {
		tDiaHigh = 85
	}
	tSysLow := profile.TargetSysLow
	if tSysLow <= 0 {
		tSysLow = 90
	}
	tDiaLow := profile.TargetDiaLow
	if tDiaLow <= 0 {
		tDiaLow = 60
	}

	if sys >= 180 || dia >= 110 {
		return "危急偏高", "level3"
	}
	if sys < tSysLow || dia < tDiaLow {
		return "偏低预警", "hypo"
	}
	if sys >= 160 || dia >= 100 {
		return "中度偏高", "level2"
	}
	if sys >= tSysHigh || dia >= tDiaHigh {
		return "高于目标", "level1"
	}
	if sys >= 120 || dia >= 80 {
		return "正常高值", "normal-high"
	}
	return "正常达标", "normal"
}

func getPeriodLabelCN(t time.Time) string {
	h := utils.ToCST(t).Hour()
	switch {
	case h >= 5 && h < 11:
		return "清晨"
	case h >= 11 && h < 14:
		return "中午"
	case h >= 14 && h < 18:
		return "下午"
	case h >= 18 && h < 22:
		return "晚上"
	default:
		return "夜间"
	}
}

func buildBPTrendSVG(records []ShareRecord, profile ShareProfileInfo) string {
	if len(records) == 0 {
		return `<div class="empty">暂无趋势数据</div>`
	}

	// Chronological order (oldest -> newest)
	n := len(records)
	asc := make([]ShareRecord, n)
	for i := 0; i < n; i++ {
		asc[i] = records[n-1-i]
	}

	const (
		svgW  = 620.0
		svgH  = 250.0
		padL  = 46.0
		padR  = 18.0
		padT  = 30.0
		padB  = 40.0
		plotW = svgW - padL - padR
		plotH = svgH - padT - padB
	)

	minVal := 50
	maxVal := 180
	for _, r := range asc {
		if r.Diastolic-10 < minVal {
			minVal = r.Diastolic - 10
		}
		if r.Systolic+12 > maxVal {
			maxVal = r.Systolic + 12
		}
	}
	yMin := math.Floor(float64(minVal)/20.0) * 20.0
	if yMin < 30 {
		yMin = 30
	}
	yMax := math.Ceil(float64(maxVal)/20.0) * 20.0
	if yMax < 180 {
		yMax = 180
	}
	yRange := yMax - yMin
	if yRange <= 0 {
		yRange = 140
	}

	xFor := func(i int) float64 {
		if n == 1 {
			return padL + plotW/2
		}
		return padL + float64(i)/float64(n-1)*plotW
	}
	yFor := func(v float64) float64 {
		return padT + plotH - (v-yMin)/yRange*plotH
	}

	tSysHigh := profile.TargetSysHigh
	if tSysHigh <= 0 {
		tSysHigh = 135
	}
	tDiaHigh := profile.TargetDiaHigh
	if tDiaHigh <= 0 {
		tDiaHigh = 85
	}
	tSysLow := profile.TargetSysLow
	if tSysLow <= 0 {
		tSysLow = 90
	}
	tDiaLow := profile.TargetDiaLow
	if tDiaLow <= 0 {
		tDiaLow = 60
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<svg viewBox="0 0 %.0f %.0f" width="100%%" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="血压趋势图">`, svgW, svgH))
	b.WriteString(`<rect x="0" y="0" width="100%" height="100%" rx="8" fill="#ffffff"/>`)

	// Legend
	b.WriteString(`<g font-size="11" fill="#4b5563">`)
	b.WriteString(`<circle cx="52" cy="14" r="4" fill="#e53935"/><text x="60" y="18">收缩压(高压)</text>`)
	b.WriteString(`<circle cx="148" cy="14" r="4" fill="#1e88e5"/><text x="156" y="18">舒张压(低压)</text>`)
	b.WriteString(fmt.Sprintf(`<line x1="246" y1="14" x2="264" y2="14" stroke="#fa8c16" stroke-width="1.5" stroke-dasharray="4,3"/><text x="268" y="18">目标上限(%d/%d)</text>`, tSysHigh, tDiaHigh))
	b.WriteString(`<circle cx="388" cy="14" r="4" fill="#722ed1"/><text x="396" y="18">偏低预警</text>`)
	b.WriteString(`</g>`)

	// Horizontal gridlines
	step := 20.0
	if yRange > 160 {
		step = 30.0
	}
	for v := yMin; v <= yMax+0.1; v += step {
		y := yFor(v)
		b.WriteString(fmt.Sprintf(`<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#eef0f3" stroke-width="1"/>`, padL, y, svgW-padR, y))
		b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="end" font-size="10" fill="#9ca3af">%.0f</text>`, padL-6, y+3.5, v))
	}

	// Target reference lines
	if float64(tSysHigh) >= yMin && float64(tSysHigh) <= yMax {
		y := yFor(float64(tSysHigh))
		b.WriteString(fmt.Sprintf(`<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#fa8c16" stroke-width="1.2" stroke-dasharray="5,4"/>`, padL, y, svgW-padR, y))
	}
	if float64(tDiaHigh) >= yMin && float64(tDiaHigh) <= yMax {
		y := yFor(float64(tDiaHigh))
		b.WriteString(fmt.Sprintf(`<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#1677ff" stroke-width="1.2" stroke-dasharray="5,4" opacity="0.7"/>`, padL, y, svgW-padR, y))
	}
	if float64(tDiaLow) >= yMin && float64(tDiaLow) <= yMax {
		y := yFor(float64(tDiaLow))
		b.WriteString(fmt.Sprintf(`<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#722ed1" stroke-width="1" stroke-dasharray="3,4" opacity="0.6"/>`, padL, y, svgW-padR, y))
	}

	// Polylines
	var sysPts, diaPts strings.Builder
	for i, r := range asc {
		x := xFor(i)
		if i > 0 {
			sysPts.WriteByte(' ')
			diaPts.WriteByte(' ')
		}
		sysPts.WriteString(fmt.Sprintf("%.1f,%.1f", x, yFor(float64(r.Systolic))))
		diaPts.WriteString(fmt.Sprintf("%.1f,%.1f", x, yFor(float64(r.Diastolic))))
	}
	if n > 1 {
		b.WriteString(fmt.Sprintf(`<polyline fill="none" stroke="#e53935" stroke-width="2.2" stroke-linejoin="round" stroke-linecap="round" points="%s"/>`, sysPts.String()))
		b.WriteString(fmt.Sprintf(`<polyline fill="none" stroke="#1e88e5" stroke-width="2.2" stroke-linejoin="round" stroke-linecap="round" points="%s"/>`, diaPts.String()))
	}

	// Data points (+ value labels when <= 16 points)
	showLabels := n <= 16
	for i, r := range asc {
		x := xFor(i)
		ys := yFor(float64(r.Systolic))
		yd := yFor(float64(r.Diastolic))
		sysColor := "#e53935"
		diaColor := "#1e88e5"
		if r.Systolic >= 180 {
			sysColor = "#cf1322"
		} else if r.Systolic < tSysLow {
			sysColor = "#722ed1"
		}
		if r.Diastolic >= 110 {
			diaColor = "#cf1322"
		} else if r.Diastolic < tDiaLow {
			diaColor = "#722ed1"
		}

		b.WriteString(fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="3.4" fill="%s" stroke="#fff" stroke-width="1"/>`, x, ys, sysColor))
		b.WriteString(fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="3.4" fill="%s" stroke="#fff" stroke-width="1"/>`, x, yd, diaColor))
		if showLabels {
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="middle" font-size="9.5" font-weight="600" fill="%s">%d</text>`, x, ys-7, sysColor, r.Systolic))
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="middle" font-size="9.5" font-weight="600" fill="%s">%d</text>`, x, yd+13, diaColor, r.Diastolic))
		}
	}

	// X-axis date ticks (up to 6 evenly spaced labels)
	maxTicks := 6
	if n <= maxTicks {
		for i, r := range asc {
			lbl := utils.ToCST(r.MeasuredAt).Format("01-02")
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="middle" font-size="10" fill="#6b7280">%s</text>`, xFor(i), svgH-12, lbl))
		}
	} else {
		for k := 0; k < maxTicks; k++ {
			idx := int(math.Round(float64(k) * float64(n-1) / float64(maxTicks-1)))
			lbl := utils.ToCST(asc[idx].MeasuredAt).Format("01-02")
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="middle" font-size="10" fill="#6b7280">%s</text>`, xFor(idx), svgH-12, lbl))
		}
	}

	b.WriteString(`</svg>`)
	return b.String()
}

func buildHRTrendSVG(records []ShareRecord) string {
	type hrPoint struct {
		HR   int
		Time time.Time
	}
	pts := make([]hrPoint, 0)
	for i := len(records) - 1; i >= 0; i-- {
		r := records[i]
		if r.HeartRate != nil && *r.HeartRate > 0 {
			pts = append(pts, hrPoint{HR: *r.HeartRate, Time: r.MeasuredAt})
		}
	}
	if len(pts) == 0 {
		return ""
	}

	const (
		svgW  = 620.0
		svgH  = 180.0
		padL  = 46.0
		padR  = 18.0
		padT  = 20.0
		padB  = 34.0
		plotW = svgW - padL - padR
		plotH = svgH - padT - padB
	)

	minHR, maxHR := 50, 110
	for _, p := range pts {
		if p.HR-10 < minHR {
			minHR = p.HR - 10
		}
		if p.HR+10 > maxHR {
			maxHR = p.HR + 10
		}
	}
	yMin := math.Floor(float64(minHR)/20.0) * 20.0
	if yMin < 30 {
		yMin = 30
	}
	yMax := math.Ceil(float64(maxHR)/20.0) * 20.0
	yRange := yMax - yMin
	if yRange <= 0 {
		yRange = 80
	}

	n := len(pts)
	xFor := func(i int) float64 {
		if n == 1 {
			return padL + plotW/2
		}
		return padL + float64(i)/float64(n-1)*plotW
	}
	yFor := func(v float64) float64 {
		return padT + plotH - (v-yMin)/yRange*plotH
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<svg viewBox="0 0 %.0f %.0f" width="100%%" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="心率趋势图">`, svgW, svgH))
	b.WriteString(`<rect x="0" y="0" width="100%" height="100%" rx="8" fill="#ffffff"/>`)

	for v := yMin; v <= yMax+0.1; v += 20 {
		y := yFor(v)
		b.WriteString(fmt.Sprintf(`<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#eef0f3" stroke-width="1"/>`, padL, y, svgW-padR, y))
		b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="end" font-size="10" fill="#9ca3af">%.0f</text>`, padL-6, y+3.5, v))
	}

	var linePts strings.Builder
	for i, p := range pts {
		if i > 0 {
			linePts.WriteByte(' ')
		}
		linePts.WriteString(fmt.Sprintf("%.1f,%.1f", xFor(i), yFor(float64(p.HR))))
	}
	if n > 1 {
		b.WriteString(fmt.Sprintf(`<polyline fill="none" stroke="#10b981" stroke-width="2.2" stroke-linejoin="round" stroke-linecap="round" points="%s"/>`, linePts.String()))
	}
	showLabels := n <= 16
	for i, p := range pts {
		x := xFor(i)
		y := yFor(float64(p.HR))
		b.WriteString(fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="3.2" fill="#10b981" stroke="#fff" stroke-width="1"/>`, x, y))
		if showLabels {
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="middle" font-size="9.5" fill="#047857">%d</text>`, x, y-7, p.HR))
		}
	}

	maxTicks := 6
	if n <= maxTicks {
		for i, p := range pts {
			lbl := utils.ToCST(p.Time).Format("01-02")
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="middle" font-size="10" fill="#6b7280">%s</text>`, xFor(i), svgH-10, lbl))
		}
	} else {
		for k := 0; k < maxTicks; k++ {
			idx := int(math.Round(float64(k) * float64(n-1) / float64(maxTicks-1)))
			lbl := utils.ToCST(pts[idx].Time).Format("01-02")
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" text-anchor="middle" font-size="10" fill="#6b7280">%s</text>`, xFor(idx), svgH-10, lbl))
		}
	}

	b.WriteString(`</svg>`)
	return b.String()
}

func buildMedicationsHTML(meds []ShareMedication) string {
	if len(meds) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<div class="card"><div class="section-title">当前在用降压药物与依从性</div>`)
	b.WriteString(`<table class="med-table"><thead><tr><th>药物名称</th><th>剂量</th><th>频次/时段</th><th>服药依从率</th></tr></thead><tbody>`)
	for _, m := range meds {
		name := html.EscapeString(m.Name)
		if m.BrandName != "" {
			name += fmt.Sprintf("（%s）", html.EscapeString(m.BrandName))
		}
		dosage := html.EscapeString(m.Dosage)
		if dosage == "" {
			dosage = "--"
		}
		freqParts := make([]string, 0, 2)
		if m.Frequency != "" {
			freqParts = append(freqParts, html.EscapeString(m.Frequency))
		}
		if len(m.ScheduleTimes) > 0 {
			freqParts = append(freqParts, html.EscapeString(strings.Join(m.ScheduleTimes, "/")))
		}
		freqStr := strings.Join(freqParts, " · ")
		if freqStr == "" {
			freqStr = "--"
		}
		adhText := fmt.Sprintf("%.0f%% (%d/%d)", m.AdherenceRate, m.TakenCount, m.ExpectedCount)
		b.WriteString(fmt.Sprintf(`<tr><td><strong>%s</strong></td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			name, dosage, freqStr, adhText))
	}
	b.WriteString(`</tbody></table></div>`)
	return b.String()
}

func buildRecordsHTML(records []ShareRecord, profile ShareProfileInfo) string {
	grouped := make(map[string][]ShareRecord)
	dateOrder := make([]string, 0)

	for _, r := range records {
		t := utils.ToCST(r.MeasuredAt)
		dateKey := fmt.Sprintf("%d年%d月%d日", t.Year(), t.Month(), t.Day())
		if _, exists := grouped[dateKey]; !exists {
			dateOrder = append(dateOrder, dateKey)
		}
		grouped[dateKey] = append(grouped[dateKey], r)
	}

	var b strings.Builder
	for _, date := range dateOrder {
		group := grouped[date]
		b.WriteString(fmt.Sprintf(`<div class="date-group"><div class="date-header">%s</div>`, date))
		for _, r := range group {
			t := utils.ToCST(r.MeasuredAt)
			timeStr := t.Format("15:04")
			period := getPeriodLabelCN(t)
			label, class := getBPLevelForProfile(r.Systolic, r.Diastolic, profile)

			valClass := ""
			if class == "hypo" {
				valClass = " hypo"
			} else if class == "level3" {
				valClass = " crit"
			}

			hrStr := "--"
			if r.HeartRate != nil && *r.HeartRate > 0 {
				hrStr = strconv.Itoa(*r.HeartRate) + " bpm"
			}

			extraHTML := ""
			if len(r.Tags) > 0 || strings.TrimSpace(r.Note) != "" || (r.Arm != "" && r.Arm != "unknown") {
				var extra strings.Builder
				extra.WriteString(`<div class="record-extra">`)
				if r.Arm == "left" {
					extra.WriteString(`<span class="tag-pill">左臂</span>`)
				} else if r.Arm == "right" {
					extra.WriteString(`<span class="tag-pill">右臂</span>`)
				}
				for _, tag := range r.Tags {
					extra.WriteString(fmt.Sprintf(`<span class="tag-pill">%s</span>`, html.EscapeString(tag)))
				}
				if strings.TrimSpace(r.Note) != "" {
					extra.WriteString(fmt.Sprintf(`<span>备注：%s</span>`, html.EscapeString(r.Note)))
				}
				extra.WriteString(`</div>`)
				extraHTML = extra.String()
			}

			b.WriteString(fmt.Sprintf(`
        <div class="record-card">
          <div class="record-row">
            <div class="record-left">
              <div class="record-time">%s</div>
              <div class="record-period">%s</div>
            </div>
            <div class="bp-value%s">%d/%d</div>
            <div class="record-right">
              <span class="bp-tag %s">%s</span>
              <span class="hr-value">♥ %s</span>
            </div>
          </div>%s
        </div>`, timeStr, period, valClass, r.Systolic, r.Diastolic, class, label, hrStr, extraHTML))
		}
		b.WriteString(`</div>`)
	}
	return b.String()
}
