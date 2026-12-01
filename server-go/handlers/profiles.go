package handlers

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bbflow-server/config"
	"bbflow-server/db"
	"bbflow-server/logging"
	"bbflow-server/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

var (
	ErrProfileNotFound  = errors.New("健康档案不存在")
	ErrProfileForbidden = errors.New("无权访问或修改该健康档案")
)

type LatestBPSummary struct {
	Systolic   int       `json:"systolic"`
	Diastolic  int       `json:"diastolic"`
	HeartRate  *int      `json:"heart_rate"`
	MeasuredAt time.Time `json:"measured_at"`
}

type HealthProfile struct {
	ID             int              `json:"id"`
	OwnerOpenID    string           `json:"owner_openid"`
	DisplayName    string           `json:"display_name"`
	Relation       string           `json:"relation"`
	BirthYear      *int             `json:"birth_year"`
	TargetSysHigh  int              `json:"target_sys_high"`
	TargetDiaHigh  int              `json:"target_dia_high"`
	TargetSysLow   int              `json:"target_sys_low"`
	TargetDiaLow   int              `json:"target_dia_low"`
	Conditions     []string         `json:"conditions"`
	EmergencyPhone string           `json:"emergency_phone"`
	IsDefault         bool             `json:"is_default"`
	Role              string           `json:"role"`
	BindingID         *int             `json:"binding_id,omitempty"`
	Remark            string           `json:"remark,omitempty"`
	OriginDisplayName string           `json:"origin_display_name,omitempty"`
	Source            string           `json:"source,omitempty"`
	CreatedAt         time.Time        `json:"created_at"`
	LatestBP          *LatestBPSummary `json:"latest_bp,omitempty"`
	TodayMeasured     bool             `json:"today_measured"`
	TodayMedTaken     int              `json:"today_med_taken"`
	TodayMedTotal     int              `json:"today_med_total"`
}

func resolveCaredDisplayName(originName, ownerNickname, remark string) string {
	if r := strings.TrimSpace(remark); r != "" {
		return r
	}
	orig := strings.TrimSpace(originName)
	if orig != "" && orig != "本人" {
		return orig
	}
	if nick := strings.TrimSpace(ownerNickname); nick != "" {
		return nick
	}
	if orig != "" {
		return orig
	}
	return "家人"
}

func parseConditionsJSON(raw string) []string {
	var list []string
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &list); err == nil && list != nil {
			return list
		}
	}
	return []string{}
}

func encodeConditionsJSON(list []string) string {
	if list == nil {
		list = []string{}
	}
	cleaned := make([]string, 0, len(list))
	seen := make(map[string]bool)
	for _, item := range list {
		s := strings.TrimSpace(item)
		if s != "" && !seen[s] {
			seen[s] = true
			cleaned = append(cleaned, s)
		}
	}
	b, err := json.Marshal(cleaned)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func recommendBPTargets(birthYear *int, conditions []string) (sysHigh, diaHigh int) {
	nowYear := utils.NowCST().Year()
	if birthYear != nil && *birthYear > 1900 && *birthYear <= nowYear {
		age := nowYear - *birthYear
		if age >= 80 {
			return 150, 90
		}
		if age >= 65 {
			return 140, 90
		}
	}

	for _, c := range conditions {
		lc := strings.ToLower(strings.TrimSpace(c))
		if strings.Contains(lc, "diabetes") || strings.Contains(lc, "糖尿") ||
			strings.Contains(lc, "kidney") || strings.Contains(lc, "ckd") || strings.Contains(lc, "肾") ||
			strings.Contains(lc, "coronary") || strings.Contains(lc, "cad") || strings.Contains(lc, "冠心") {
			return 130, 80
		}
	}

	return 135, 85
}

func backfillProfileRecords(ctx context.Context, openid string, profileID int) {
	_, _ = db.Pool.Exec(ctx,
		`UPDATE bp_records SET profile_id = $1 WHERE user_id = $2 AND profile_id IS NULL`,
		profileID, openid)
	_, _ = db.Pool.Exec(ctx,
		`UPDATE medications SET profile_id = $1 WHERE user_id = $2 AND profile_id IS NULL`,
		profileID, openid)
	_, _ = db.Pool.Exec(ctx,
		`UPDATE medication_logs SET profile_id = $1 WHERE user_id = $2 AND profile_id IS NULL`,
		profileID, openid)
	_, _ = db.Pool.Exec(ctx,
		`UPDATE share_tokens SET profile_id = $1 WHERE user_id = $2 AND profile_id IS NULL`,
		profileID, openid)
}

// EnsureDefaultProfile ensures a default "本人" profile exists for openid,
// backfills any legacy bp_records/medications with profile_id IS NULL,
// and returns the default profile ID.
func EnsureDefaultProfile(ctx context.Context, openid string) (int, error) {
	var profileID int
	err := db.Pool.QueryRow(ctx,
		`SELECT id FROM health_profiles
		 WHERE owner_openid = $1 AND is_default = TRUE
		 ORDER BY id ASC LIMIT 1`,
		openid).Scan(&profileID)
	if err == nil {
		backfillProfileRecords(ctx, openid, profileID)
		return profileID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("failed to query default profile: %w", err)
	}

	// Acquire per-user advisory transaction lock to avoid duplicate default profiles on concurrent requests
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to begin profile transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, openid); err != nil {
		return 0, fmt.Errorf("failed to acquire profile lock: %w", err)
	}

	err = tx.QueryRow(ctx,
		`SELECT id FROM health_profiles
		 WHERE owner_openid = $1 AND is_default = TRUE
		 ORDER BY id ASC LIMIT 1`,
		openid).Scan(&profileID)
	if errors.Is(err, pgx.ErrNoRows) {
		// If user already has any profile, promote the earliest one; otherwise create "本人"
		err = tx.QueryRow(ctx,
			`SELECT id FROM health_profiles
			 WHERE owner_openid = $1
			 ORDER BY id ASC LIMIT 1`,
			openid).Scan(&profileID)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx,
				`INSERT INTO health_profiles
				 (owner_openid, display_name, relation, target_sys_high, target_dia_high, target_sys_low, target_dia_low, conditions, emergency_phone, is_default)
				 VALUES ($1, '本人', 'self', 135, 85, 90, 60, '[]', '', TRUE)
				 RETURNING id`,
				openid).Scan(&profileID)
			if err != nil {
				return 0, fmt.Errorf("failed to create default profile: %w", err)
			}
		} else if err == nil {
			_, _ = tx.Exec(ctx, `UPDATE health_profiles SET is_default = TRUE, updated_at = NOW() WHERE id = $1`, profileID)
		} else {
			return 0, fmt.Errorf("failed to query existing profiles: %w", err)
		}
	} else if err != nil {
		return 0, fmt.Errorf("failed to re-check default profile: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("failed to commit default profile: %w", err)
	}

	backfillProfileRecords(ctx, openid, profileID)
	return profileID, nil
}

func getProfileByID(ctx context.Context, profileID int) (*HealthProfile, error) {
	var p HealthProfile
	var condStr string
	err := db.Pool.QueryRow(ctx,
		`SELECT id, owner_openid, display_name, relation, birth_year,
		        target_sys_high, target_dia_high, target_sys_low, target_dia_low,
		        COALESCE(conditions, '[]'), COALESCE(emergency_phone, ''), is_default, created_at
		 FROM health_profiles
		 WHERE id = $1`,
		profileID).Scan(
		&p.ID, &p.OwnerOpenID, &p.DisplayName, &p.Relation, &p.BirthYear,
		&p.TargetSysHigh, &p.TargetDiaHigh, &p.TargetSysLow, &p.TargetDiaLow,
		&condStr, &p.EmergencyPhone, &p.IsDefault, &p.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrProfileNotFound
		}
		return nil, err
	}
	p.Conditions = parseConditionsJSON(condStr)
	return &p, nil
}

// ResolveProfileAccess verifies openid has read (or write, if requireWrite=true) access
// to requestedProfileID. When requestedProfileID <= 0, resolves to the user's default profile.
func ResolveProfileAccess(ctx context.Context, openid string, requestedProfileID int, requireWrite bool) (*HealthProfile, error) {
	if requestedProfileID <= 0 {
		defaultID, err := EnsureDefaultProfile(ctx, openid)
		if err != nil {
			return nil, err
		}
		requestedProfileID = defaultID
	}

	profile, err := getProfileByID(ctx, requestedProfileID)
	if err != nil {
		return nil, err
	}

	if profile.OwnerOpenID == openid {
		profile.Role = "owner"
		if profile.IsDefault {
			backfillProfileRecords(ctx, openid, profile.ID)
		}
		return profile, nil
	}

	var bindingID int
	var role, remark, shareToken, ownerNickname string
	var tokenRevoked bool
	err = db.Pool.QueryRow(ctx,
		`SELECT cb.id, cb.role, COALESCE(cb.remark, ''), COALESCE(cb.share_token, ''),
		        COALESCE(st.is_revoked, FALSE), COALESCE(u.nickname, '')
		 FROM care_bindings cb
		 LEFT JOIN share_tokens st ON cb.share_token <> '' AND st.token = cb.share_token
		 LEFT JOIN users u ON u.openid = $3
		 WHERE cb.profile_id = $1 AND cb.caregiver_openid = $2`,
		profile.ID, openid, profile.OwnerOpenID).Scan(&bindingID, &role, &remark, &shareToken, &tokenRevoked, &ownerNickname)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrProfileForbidden
		}
		return nil, err
	}
	if shareToken != "" && tokenRevoked {
		return nil, ErrProfileForbidden
	}

	profile.Role = role
	profile.BindingID = &bindingID
	profile.OriginDisplayName = profile.DisplayName
	profile.Remark = remark
	profile.DisplayName = resolveCaredDisplayName(profile.OriginDisplayName, ownerNickname, remark)
	if shareToken != "" {
		profile.Source = "share_link"
	} else {
		profile.Source = "care_code"
	}

	if requireWrite && role != "manager" {
		return nil, ErrProfileForbidden
	}

	return profile, nil
}

// QueryProfileIDParam parses profile_id or profileId from the query string.
func QueryProfileIDParam(c *gin.Context) int {
	raw := strings.TrimSpace(c.Query("profile_id"))
	if raw == "" {
		raw = strings.TrimSpace(c.Query("profileId"))
	}
	if raw == "" {
		return 0
	}
	id, err := strconv.Atoi(raw)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func truncateProfileText(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

func normalizeProfileRelation(raw string) string {
	return truncateProfileText(strings.TrimSpace(raw), 20)
}

// NotifyCaregiversOnCritical sends a best-effort WeChat subscribe alert to bound caregivers
// who have subscribe_quota > 0 and decrements their quota.
func NotifyCaregiversOnCritical(ctx context.Context, profile *HealthProfile, sys, dia int, isHypo bool) {
	templateID := config.AppConfig.SubscribeMedTemplateID
	if templateID == "" || profile == nil || db.Pool == nil {
		return
	}

	rows, err := db.Pool.Query(ctx, `
		SELECT cb.caregiver_openid
		FROM care_bindings cb
		JOIN users u ON u.openid = cb.caregiver_openid
		WHERE cb.profile_id = $1 AND COALESCE(u.subscribe_quota, 0) > 0
	`, profile.ID)
	if err != nil {
		slog.Warn("failed to query caregivers for critical bp alert", "profile_id", profile.ID, "error", err)
		return
	}
	defer rows.Close()

	var caregivers []string
	for rows.Next() {
		var cg string
		if err := rows.Scan(&cg); err == nil && cg != "" {
			caregivers = append(caregivers, cg)
		}
	}
	if len(caregivers) == 0 {
		return
	}

	title := profile.DisplayName + "血压异常预警"
	if isHypo {
		title = profile.DisplayName + "血压偏低预警"
	}
	timeStr := utils.NowCST().Format("2006-01-02 15:04")
	detail := fmt.Sprintf("高压%d/低压%d，请及时关注", sys, dia)

	data := map[string]map[string]string{
		"thing1": {"value": truncateProfileText(title, 20)},
		"time2":  {"value": timeStr},
		"thing3": {"value": truncateProfileText(detail, 20)},
	}

	for _, caregiverOpenID := range caregivers {
		if err := utils.SendSubscribeMessage(caregiverOpenID, templateID, "pages/family/index", data); err != nil {
			slog.Warn("failed to send critical bp alert to caregiver",
				"profile_id", profile.ID, "caregiver", caregiverOpenID, "error", err)
			if strings.Contains(err.Error(), "43101") {
				_, _ = db.Pool.Exec(ctx, `UPDATE users SET subscribe_quota = 0 WHERE openid = $1`, caregiverOpenID)
			}
			continue
		}
		_, _ = db.Pool.Exec(ctx,
			`UPDATE users SET subscribe_quota = GREATEST(COALESCE(subscribe_quota, 0) - 1, 0) WHERE openid = $1`,
			caregiverOpenID)
		slog.Info("critical bp alert sent to caregiver", "profile_id", profile.ID, "caregiver", caregiverOpenID)
	}
}

func parseMedScheduleSlots(scheduleJSON, reminderTime string) []string {
	var slots []string
	if strings.TrimSpace(scheduleJSON) != "" {
		if err := json.Unmarshal([]byte(scheduleJSON), &slots); err == nil {
			cleaned := make([]string, 0, len(slots))
			for _, s := range slots {
				s = strings.TrimSpace(s)
				if s != "" {
					cleaned = append(cleaned, s)
				}
			}
			if len(cleaned) > 0 {
				return cleaned
			}
		}
	}
	if strings.TrimSpace(reminderTime) != "" {
		return []string{strings.TrimSpace(reminderTime)}
	}
	return []string{"08:00"}
}

func enrichProfileSummary(ctx context.Context, p *HealthProfile, todayCST string, todayStartCST time.Time) {
	// Latest BP reading
	var sys, dia int
	var hr *int
	var measuredAt time.Time
	err := db.Pool.QueryRow(ctx,
		`SELECT systolic, diastolic, heart_rate, measured_at
		 FROM bp_records
		 WHERE profile_id = $1
		 ORDER BY measured_at DESC
		 LIMIT 1`,
		p.ID).Scan(&sys, &dia, &hr, &measuredAt)
	if err == nil {
		cstTime := utils.ToCST(measuredAt)
		p.LatestBP = &LatestBPSummary{
			Systolic:   sys,
			Diastolic:  dia,
			HeartRate:  hr,
			MeasuredAt: cstTime,
		}
		p.TodayMeasured = cstTime.Format("2006-01-02") == todayCST
	}

	// Today's medication total slots
	medRows, err := db.Pool.Query(ctx,
		`SELECT COALESCE(schedule_times, ''), COALESCE(reminder_time, '')
		 FROM medications
		 WHERE profile_id = $1 AND is_active = TRUE`,
		p.ID)
	if err == nil {
		total := 0
		for medRows.Next() {
			var schedJSON, remTime string
			if err := medRows.Scan(&schedJSON, &remTime); err == nil {
				total += len(parseMedScheduleSlots(schedJSON, remTime))
			}
		}
		medRows.Close()
		p.TodayMedTotal = total
	}

	// Today's taken medication count
	var taken int
	err = db.Pool.QueryRow(ctx,
		`SELECT COUNT(*)
		 FROM medication_logs ml
		 JOIN medications m ON m.id = ml.medication_id
		 WHERE m.profile_id = $1
		   AND m.is_active = TRUE
		   AND COALESCE(ml.skipped, FALSE) = FALSE
		   AND (
		     ml.planned_date = $2
		     OR (COALESCE(ml.planned_date, '') = '' AND ml.taken_at >= $3)
		   )`,
		p.ID, todayCST, todayStartCST.UTC()).Scan(&taken)
	if err == nil {
		p.TodayMedTaken = taken
	}
}

// ListProfiles returns both the user's own profiles and remote cared profiles with daily summaries.
func ListProfiles(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	ctx := context.Background()
	if _, err := EnsureDefaultProfile(ctx, openid); err != nil {
		log.Error("failed to ensure default profile", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "初始化健康档案失败"})
		return
	}

	nowCST := utils.NowCST()
	todayCST := nowCST.Format("2006-01-02")
	todayStartCST := time.Date(nowCST.Year(), nowCST.Month(), nowCST.Day(), 0, 0, 0, 0, utils.ChinaLoc)

	// 1. Own profiles
	ownProfiles := make([]HealthProfile, 0)
	ownRows, err := db.Pool.Query(ctx,
		`SELECT id, owner_openid, display_name, relation, birth_year,
		        target_sys_high, target_dia_high, target_sys_low, target_dia_low,
		        COALESCE(conditions, '[]'), COALESCE(emergency_phone, ''), is_default, created_at
		 FROM health_profiles
		 WHERE owner_openid = $1
		 ORDER BY is_default DESC, id ASC`,
		openid)
	if err != nil {
		log.Error("failed to query own profiles", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取健康档案失败"})
		return
	}
	for ownRows.Next() {
		var p HealthProfile
		var condStr string
		if err := ownRows.Scan(
			&p.ID, &p.OwnerOpenID, &p.DisplayName, &p.Relation, &p.BirthYear,
			&p.TargetSysHigh, &p.TargetDiaHigh, &p.TargetSysLow, &p.TargetDiaLow,
			&condStr, &p.EmergencyPhone, &p.IsDefault, &p.CreatedAt,
		); err != nil {
			continue
		}
		p.Conditions = parseConditionsJSON(condStr)
		p.Role = "owner"
		ownProfiles = append(ownProfiles, p)
	}
	ownRows.Close()

	for i := range ownProfiles {
		enrichProfileSummary(ctx, &ownProfiles[i], todayCST, todayStartCST)
	}

	// 2. Cared profiles
	caredProfiles := make([]HealthProfile, 0)
	caredRows, err := db.Pool.Query(ctx,
		`SELECT p.id, p.owner_openid, p.display_name, p.relation, p.birth_year,
		        p.target_sys_high, p.target_dia_high, p.target_sys_low, p.target_dia_low,
		        COALESCE(p.conditions, '[]'), COALESCE(p.emergency_phone, ''), p.is_default, p.created_at,
		        cb.id, cb.role, COALESCE(cb.remark, ''), COALESCE(cb.share_token, ''), COALESCE(u.nickname, '')
		 FROM care_bindings cb
		 JOIN health_profiles p ON p.id = cb.profile_id
		 LEFT JOIN share_tokens st ON cb.share_token <> '' AND st.token = cb.share_token
		 LEFT JOIN users u ON u.openid = p.owner_openid
		 WHERE cb.caregiver_openid = $1
		   AND (COALESCE(cb.share_token, '') = '' OR COALESCE(st.is_revoked, FALSE) = FALSE)
		 ORDER BY cb.created_at DESC`,
		openid)
	if err != nil {
		log.Error("failed to query cared profiles", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取亲情守护档案失败"})
		return
	}
	for caredRows.Next() {
		var p HealthProfile
		var condStr string
		var bindingID int
		var remark, shareToken, ownerNickname string
		if err := caredRows.Scan(
			&p.ID, &p.OwnerOpenID, &p.DisplayName, &p.Relation, &p.BirthYear,
			&p.TargetSysHigh, &p.TargetDiaHigh, &p.TargetSysLow, &p.TargetDiaLow,
			&condStr, &p.EmergencyPhone, &p.IsDefault, &p.CreatedAt,
			&bindingID, &p.Role, &remark, &shareToken, &ownerNickname,
		); err != nil {
			continue
		}
		p.Conditions = parseConditionsJSON(condStr)
		bID := bindingID
		p.BindingID = &bID
		p.OriginDisplayName = p.DisplayName
		p.Remark = remark
		p.DisplayName = resolveCaredDisplayName(p.OriginDisplayName, ownerNickname, remark)
		if shareToken != "" {
			p.Source = "share_link"
		} else {
			p.Source = "care_code"
		}
		caredProfiles = append(caredProfiles, p)
	}
	caredRows.Close()

	for i := range caredProfiles {
		enrichProfileSummary(ctx, &caredProfiles[i], todayCST, todayStartCST)
	}

	c.JSON(http.StatusOK, gin.H{
		"own_profiles":   ownProfiles,
		"cared_profiles": caredProfiles,
	})
}

type createProfileRequest struct {
	DisplayName    string   `json:"display_name"`
	Relation       string   `json:"relation"`
	BirthYear      *int     `json:"birth_year"`
	TargetSysHigh  int      `json:"target_sys_high"`
	TargetDiaHigh  int      `json:"target_dia_high"`
	TargetSysLow   int      `json:"target_sys_low"`
	TargetDiaLow   int      `json:"target_dia_low"`
	Conditions     []string `json:"conditions"`
	EmergencyPhone string   `json:"emergency_phone"`
}

func validateTargetBounds(sysHigh, diaHigh, sysLow, diaLow int) error {
	if sysHigh < 90 || sysHigh > 220 {
		return errors.New("高压目标值应在 90-220 mmHg 之间")
	}
	if diaHigh < 50 || diaHigh > 140 {
		return errors.New("低压目标值应在 50-140 mmHg 之间")
	}
	if sysLow < 60 || sysLow > 130 {
		return errors.New("高压偏低预警值应在 60-130 mmHg 之间")
	}
	if diaLow < 30 || diaLow > 90 {
		return errors.New("低压偏低预警值应在 30-90 mmHg 之间")
	}
	if sysLow >= sysHigh || diaLow >= diaHigh {
		return errors.New("偏低预警值必须小于控压目标上限")
	}
	return nil
}

// CreateProfile creates a new family member health profile under the current user.
func CreateProfile(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req createProfileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误"})
		return
	}

	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请输入成员称呼"})
		return
	}
	relation := normalizeProfileRelation(req.Relation)

	var birthYear *int
	if req.BirthYear != nil && *req.BirthYear > 0 {
		nowYear := utils.NowCST().Year()
		if *req.BirthYear < 1900 || *req.BirthYear > nowYear {
			c.JSON(http.StatusBadRequest, gin.H{"error": "出生年份不合法"})
			return
		}
		v := *req.BirthYear
		birthYear = &v
	}

	recSys, recDia := recommendBPTargets(birthYear, req.Conditions)
	targetSysHigh := req.TargetSysHigh
	if targetSysHigh <= 0 {
		targetSysHigh = recSys
	}
	targetDiaHigh := req.TargetDiaHigh
	if targetDiaHigh <= 0 {
		targetDiaHigh = recDia
	}
	targetSysLow := req.TargetSysLow
	if targetSysLow <= 0 {
		targetSysLow = 90
	}
	targetDiaLow := req.TargetDiaLow
	if targetDiaLow <= 0 {
		targetDiaLow = 60
	}

	if err := validateTargetBounds(targetSysHigh, targetDiaHigh, targetSysLow, targetDiaLow); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ctx := context.Background()
	if _, err := EnsureDefaultProfile(ctx, openid); err != nil {
		log.Error("failed to ensure default profile before create", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "初始化默认档案失败"})
		return
	}

	condJSON := encodeConditionsJSON(req.Conditions)
	emergencyPhone := strings.TrimSpace(req.EmergencyPhone)

	var p HealthProfile
	var returnedCond string
	err := db.Pool.QueryRow(ctx,
		`INSERT INTO health_profiles
		 (owner_openid, display_name, relation, birth_year, target_sys_high, target_dia_high, target_sys_low, target_dia_low, conditions, emergency_phone, is_default)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, FALSE)
		 RETURNING id, owner_openid, display_name, relation, birth_year,
		           target_sys_high, target_dia_high, target_sys_low, target_dia_low,
		           COALESCE(conditions, '[]'), COALESCE(emergency_phone, ''), is_default, created_at`,
		openid, displayName, relation, birthYear,
		targetSysHigh, targetDiaHigh, targetSysLow, targetDiaLow,
		condJSON, emergencyPhone,
	).Scan(
		&p.ID, &p.OwnerOpenID, &p.DisplayName, &p.Relation, &p.BirthYear,
		&p.TargetSysHigh, &p.TargetDiaHigh, &p.TargetSysLow, &p.TargetDiaLow,
		&returnedCond, &p.EmergencyPhone, &p.IsDefault, &p.CreatedAt,
	)
	if err != nil {
		log.Error("failed to create health profile", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建健康档案失败"})
		return
	}

	p.Conditions = parseConditionsJSON(returnedCond)
	p.Role = "owner"

	c.JSON(http.StatusCreated, gin.H{
		"id":      p.ID,
		"profile": p,
		"message": "健康档案创建成功",
	})
}

type updateProfileRequest struct {
	DisplayName    *string   `json:"display_name"`
	Relation       *string   `json:"relation"`
	BirthYear      *int      `json:"birth_year"`
	TargetSysHigh  *int      `json:"target_sys_high"`
	TargetDiaHigh  *int      `json:"target_dia_high"`
	TargetSysLow   *int      `json:"target_sys_low"`
	TargetDiaLow   *int      `json:"target_dia_low"`
	Conditions     *[]string `json:"conditions"`
	EmergencyPhone *string   `json:"emergency_phone"`
}

// UpdateProfile updates an existing profile (owner or caregiver with manager role).
func UpdateProfile(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	profileID, err := strconv.Atoi(c.Param("id"))
	if err != nil || profileID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的档案ID"})
		return
	}

	ctx := context.Background()
	existing, err := ResolveProfileAccess(ctx, openid, profileID, true)
	if err != nil {
		if errors.Is(err, ErrProfileNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		} else if errors.Is(err, ErrProfileForbidden) {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询健康档案失败"})
		}
		return
	}

	var req updateProfileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误"})
		return
	}

	displayName := existing.DisplayName
	if req.DisplayName != nil {
		trimmed := strings.TrimSpace(*req.DisplayName)
		if trimmed == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "成员称呼不能为空"})
			return
		}
		displayName = trimmed
	}

	relation := existing.Relation
	if req.Relation != nil {
		relation = normalizeProfileRelation(*req.Relation)
	}

	birthYear := existing.BirthYear
	if req.BirthYear != nil {
		if *req.BirthYear <= 0 {
			birthYear = nil
		} else {
			nowYear := utils.NowCST().Year()
			if *req.BirthYear < 1900 || *req.BirthYear > nowYear {
				c.JSON(http.StatusBadRequest, gin.H{"error": "出生年份不合法"})
				return
			}
			v := *req.BirthYear
			birthYear = &v
		}
	}

	conditions := existing.Conditions
	if req.Conditions != nil {
		conditions = *req.Conditions
	}

	targetSysHigh := existing.TargetSysHigh
	if req.TargetSysHigh != nil && *req.TargetSysHigh > 0 {
		targetSysHigh = *req.TargetSysHigh
	}
	targetDiaHigh := existing.TargetDiaHigh
	if req.TargetDiaHigh != nil && *req.TargetDiaHigh > 0 {
		targetDiaHigh = *req.TargetDiaHigh
	}
	targetSysLow := existing.TargetSysLow
	if req.TargetSysLow != nil && *req.TargetSysLow > 0 {
		targetSysLow = *req.TargetSysLow
	}
	targetDiaLow := existing.TargetDiaLow
	if req.TargetDiaLow != nil && *req.TargetDiaLow > 0 {
		targetDiaLow = *req.TargetDiaLow
	}

	if err := validateTargetBounds(targetSysHigh, targetDiaHigh, targetSysLow, targetDiaLow); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	emergencyPhone := existing.EmergencyPhone
	if req.EmergencyPhone != nil {
		emergencyPhone = strings.TrimSpace(*req.EmergencyPhone)
	}

	condJSON := encodeConditionsJSON(conditions)

	var updated HealthProfile
	var returnedCond string
	err = db.Pool.QueryRow(ctx,
		`UPDATE health_profiles
		 SET display_name = $1, relation = $2, birth_year = $3,
		     target_sys_high = $4, target_dia_high = $5, target_sys_low = $6, target_dia_low = $7,
		     conditions = $8, emergency_phone = $9, updated_at = NOW()
		 WHERE id = $10
		 RETURNING id, owner_openid, display_name, relation, birth_year,
		           target_sys_high, target_dia_high, target_sys_low, target_dia_low,
		           COALESCE(conditions, '[]'), COALESCE(emergency_phone, ''), is_default, created_at`,
		displayName, relation, birthYear,
		targetSysHigh, targetDiaHigh, targetSysLow, targetDiaLow,
		condJSON, emergencyPhone, profileID,
	).Scan(
		&updated.ID, &updated.OwnerOpenID, &updated.DisplayName, &updated.Relation, &updated.BirthYear,
		&updated.TargetSysHigh, &updated.TargetDiaHigh, &updated.TargetSysLow, &updated.TargetDiaLow,
		&returnedCond, &updated.EmergencyPhone, &updated.IsDefault, &updated.CreatedAt,
	)
	if err != nil {
		log.Error("failed to update profile", "profile_id", profileID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新健康档案失败"})
		return
	}

	updated.Conditions = parseConditionsJSON(returnedCond)
	updated.Role = existing.Role
	updated.BindingID = existing.BindingID

	c.JSON(http.StatusOK, gin.H{
		"profile": updated,
		"message": "健康档案已更新",
	})
}

// DeleteProfile deletes a non-default profile owned by the current user and its associated records.
func DeleteProfile(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	profileID, err := strconv.Atoi(c.Param("id"))
	if err != nil || profileID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的档案ID"})
		return
	}

	ctx := context.Background()
	profile, err := getProfileByID(ctx, profileID)
	if err != nil {
		if errors.Is(err, ErrProfileNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询档案失败"})
		}
		return
	}

	if profile.OwnerOpenID != openid {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅档案创建者可删除档案"})
		return
	}
	if profile.IsDefault {
		c.JSON(http.StatusBadRequest, gin.H{"error": "默认档案不可删除"})
		return
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		log.Error("failed to start delete profile tx", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除档案失败"})
		return
	}
	defer tx.Rollback(ctx)

	_, _ = tx.Exec(ctx, `DELETE FROM medication_logs WHERE profile_id = $1 OR medication_id IN (SELECT id FROM medications WHERE profile_id = $1)`, profileID)
	_, _ = tx.Exec(ctx, `DELETE FROM medications WHERE profile_id = $1`, profileID)
	_, _ = tx.Exec(ctx, `DELETE FROM bp_records WHERE profile_id = $1`, profileID)
	_, _ = tx.Exec(ctx, `DELETE FROM share_tokens WHERE profile_id = $1`, profileID)

	if _, err := tx.Exec(ctx, `DELETE FROM health_profiles WHERE id = $1 AND owner_openid = $2`, profileID, openid); err != nil {
		log.Error("failed to delete health profile", "profile_id", profileID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除档案失败"})
		return
	}

	if err := tx.Commit(ctx); err != nil {
		log.Error("failed to commit delete profile", "profile_id", profileID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除档案失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "档案已删除"})
}

func generateSixDigitCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()+100000), nil
}

// GenerateCareCode creates a 6-digit numeric invite code valid for 24 hours.
func GenerateCareCode(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	profileID, err := strconv.Atoi(c.Param("id"))
	if err != nil || profileID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的档案ID"})
		return
	}

	ctx := context.Background()
	profile, err := getProfileByID(ctx, profileID)
	if err != nil {
		if errors.Is(err, ErrProfileNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询档案失败"})
		}
		return
	}
	if profile.OwnerOpenID != openid {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅档案创建者可生成亲情守护码"})
		return
	}

	var req struct {
		Role string `json:"role"`
	}
	_ = c.ShouldBindJSON(&req)
	role := strings.TrimSpace(req.Role)
	if role == "" {
		role = "viewer"
	}
	if role != "viewer" && role != "manager" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "权限角色仅支持 viewer 或 manager"})
		return
	}

	expiresAt := utils.NowCST().Add(24 * time.Hour)
	var code string
	var insertErr error
	for attempt := 0; attempt < 5; attempt++ {
		code, err = generateSixDigitCode()
		if err != nil {
			log.Error("failed to generate random care code", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "生成亲情码失败"})
			return
		}
		_, insertErr = db.Pool.Exec(ctx,
			`INSERT INTO care_invite_codes (code, profile_id, creator_openid, role, expires_at)
			 VALUES ($1, $2, $3, $4, $5)`,
			code, profileID, openid, role, expiresAt)
		if insertErr == nil {
			break
		}
	}
	if insertErr != nil {
		log.Error("failed to save care invite code", "error", insertErr)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存亲情码失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":         code,
		"profile_id":   profile.ID,
		"profile_name": profile.DisplayName,
		"role":         role,
		"expires_at":   expiresAt,
	})
}

// BindCareProfile binds the current user as a caregiver to the profile referenced by a 6-digit code.
func BindCareProfile(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req struct {
		Code   string `json:"code"`
		Remark string `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请输入6位数字亲情码"})
		return
	}
	code := strings.TrimSpace(req.Code)
	if len(code) != 6 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请输入完整的6位数字亲情码"})
		return
	}
	remark := truncateProfileText(strings.TrimSpace(req.Remark), 20)

	ctx := context.Background()
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "绑定失败，请稍后重试"})
		return
	}
	defer tx.Rollback(ctx)

	var profileID int
	var creatorOpenID, role string
	var expiresAt time.Time
	var usedBy *string

	err = tx.QueryRow(ctx,
		`SELECT profile_id, creator_openid, role, expires_at, used_by
		 FROM care_invite_codes
		 WHERE code = $1
		 FOR UPDATE`,
		code).Scan(&profileID, &creatorOpenID, &role, &expiresAt, &usedBy)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "亲情码无效，请核对后重试"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "验证亲情码失败"})
		}
		return
	}

	if usedBy != nil && *usedBy != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该亲情码已被使用"})
		return
	}
	if time.Now().After(expiresAt) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该亲情码已过期，请让家人重新生成"})
		return
	}
	if creatorOpenID == openid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "这是您自己的档案，无需绑定"})
		return
	}

	res, err := tx.Exec(ctx,
		`UPDATE care_invite_codes SET used_by = $1, used_at = NOW() WHERE code = $2 AND used_by IS NULL`,
		openid, code)
	if err != nil || res.RowsAffected() == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该亲情码已被使用"})
		return
	}

	var bindingID int
	var savedRemark, savedShareToken string
	err = tx.QueryRow(ctx,
		`INSERT INTO care_bindings (profile_id, caregiver_openid, role, remark)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (profile_id, caregiver_openid) DO UPDATE
		 SET role = EXCLUDED.role,
		     remark = CASE WHEN EXCLUDED.remark <> '' THEN EXCLUDED.remark ELSE care_bindings.remark END
		 RETURNING id, COALESCE(remark, ''), COALESCE(share_token, '')`,
		profileID, openid, role, remark).Scan(&bindingID, &savedRemark, &savedShareToken)
	if err != nil {
		log.Error("failed to create care binding", "profile_id", profileID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "建立亲情守护关系失败"})
		return
	}

	if err := tx.Commit(ctx); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "绑定提交失败"})
		return
	}

	profile, err := getProfileByID(ctx, profileID)
	if err == nil {
		var ownerNickname string
		_ = db.Pool.QueryRow(ctx, `SELECT COALESCE(nickname, '') FROM users WHERE openid = $1`, profile.OwnerOpenID).Scan(&ownerNickname)
		profile.Role = role
		bID := bindingID
		profile.BindingID = &bID
		profile.OriginDisplayName = profile.DisplayName
		profile.Remark = savedRemark
		profile.DisplayName = resolveCaredDisplayName(profile.OriginDisplayName, ownerNickname, savedRemark)
		if savedShareToken != "" {
			profile.Source = "share_link"
		} else {
			profile.Source = "care_code"
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"message":    "亲情守护绑定成功",
		"binding_id": bindingID,
		"profile":    profile,
	})
}

// UpdateCareBindingRemark updates the caregiver's custom remark for a cared profile.
func UpdateCareBindingRemark(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	bindingID, err := strconv.Atoi(c.Param("bindingId"))
	if err != nil || bindingID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的绑定ID"})
		return
	}

	var req struct {
		Remark string `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误"})
		return
	}
	remark := truncateProfileText(strings.TrimSpace(req.Remark), 20)

	ctx := context.Background()
	res, err := db.Pool.Exec(ctx,
		`UPDATE care_bindings SET remark = $1 WHERE id = $2 AND caregiver_openid = $3`,
		remark, bindingID, openid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新家人备注失败"})
		return
	}

	if res.RowsAffected() == 0 {
		var existingOwner string
		qErr := db.Pool.QueryRow(ctx, `SELECT caregiver_openid FROM care_bindings WHERE id = $1`, bindingID).Scan(&existingOwner)
		if errors.Is(qErr, pgx.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "亲情守护绑定不存在"})
			return
		}
		if qErr == nil && existingOwner != openid {
			c.JSON(http.StatusForbidden, gin.H{"error": "无权修改该家人备注"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新家人备注失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message": "备注已更新",
		"remark":  remark,
	})
}

// ListProfileCaregivers returns all caregivers currently bound to a profile owned by the current user.
func ListProfileCaregivers(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	profileID, err := strconv.Atoi(c.Param("id"))
	if err != nil || profileID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的档案ID"})
		return
	}

	ctx := context.Background()
	profile, err := getProfileByID(ctx, profileID)
	if err != nil {
		if errors.Is(err, ErrProfileNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询档案失败"})
		}
		return
	}
	if profile.OwnerOpenID != openid {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅档案创建者可查看守护成员列表"})
		return
	}

	rows, err := db.Pool.Query(ctx,
		`SELECT cb.id, cb.profile_id, cb.caregiver_openid,
		        COALESCE(NULLIF(u.nickname, ''), '家人'),
		        COALESCE(u.avatar_url, ''),
		        cb.role, cb.created_at,
		        COALESCE(cb.share_token, ''),
		        COALESCE(st.remark, '')
		 FROM care_bindings cb
		 LEFT JOIN users u ON u.openid = cb.caregiver_openid
		 LEFT JOIN share_tokens st ON cb.share_token <> '' AND st.token = cb.share_token
		 WHERE cb.profile_id = $1
		 ORDER BY cb.created_at DESC`,
		profileID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "获取守护成员失败"})
		return
	}
	defer rows.Close()

	type caregiverItem struct {
		ID              int       `json:"id"`
		BindingID       int       `json:"binding_id"`
		ProfileID       int       `json:"profile_id"`
		CaregiverOpenID string    `json:"caregiver_openid"`
		Nickname        string    `json:"nickname"`
		AvatarURL       string    `json:"avatar_url"`
		Role            string    `json:"role"`
		Source          string    `json:"source"`
		ShareRemark     string    `json:"share_remark,omitempty"`
		CreatedAt       time.Time `json:"created_at"`
	}

	caregivers := make([]caregiverItem, 0)
	for rows.Next() {
		var item caregiverItem
		var shareToken string
		if err := rows.Scan(
			&item.ID, &item.ProfileID, &item.CaregiverOpenID,
			&item.Nickname, &item.AvatarURL, &item.Role, &item.CreatedAt,
			&shareToken, &item.ShareRemark,
		); err != nil {
			continue
		}
		item.BindingID = item.ID
		if shareToken != "" {
			item.Source = "share_link"
		} else {
			item.Source = "care_code"
		}
		caregivers = append(caregivers, item)
	}

	c.JSON(http.StatusOK, gin.H{"caregivers": caregivers})
}

// DeleteCareBinding removes a care binding. Allowed for either the profile owner or the caregiver.
func DeleteCareBinding(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	bindingID, err := strconv.Atoi(c.Param("bindingId"))
	if err != nil || bindingID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的绑定ID"})
		return
	}

	ctx := context.Background()
	var caregiverOpenID, ownerOpenID string
	err = db.Pool.QueryRow(ctx,
		`SELECT cb.caregiver_openid, hp.owner_openid
		 FROM care_bindings cb
		 JOIN health_profiles hp ON hp.id = cb.profile_id
		 WHERE cb.id = $1`,
		bindingID).Scan(&caregiverOpenID, &ownerOpenID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "亲情守护绑定不存在"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询绑定关系失败"})
		}
		return
	}

	if openid != caregiverOpenID && openid != ownerOpenID {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权解除该亲情守护绑定"})
		return
	}

	if _, err := db.Pool.Exec(ctx, `DELETE FROM care_bindings WHERE id = $1`, bindingID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "解除绑定失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "已解除亲情守护绑定"})
}
