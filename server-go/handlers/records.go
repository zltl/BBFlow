package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bbflow-server/db"
	"bbflow-server/utils"

	"github.com/gin-gonic/gin"
)

type BPRecord struct {
	ID         int       `json:"id"`
	UserID     string    `json:"user_id"`
	ProfileID  *int      `json:"profile_id"`
	Systolic   int       `json:"systolic"`
	Diastolic  int       `json:"diastolic"`
	HeartRate  *int      `json:"heart_rate"`
	MeasuredAt time.Time `json:"measured_at"`
	Tags       string    `json:"tags"`
	Note       string    `json:"note"`
	Arm        string    `json:"arm"`
	Posture    string    `json:"posture"`
	CreatedAt  time.Time `json:"created_at"`
}

type CreateRecordRequest struct {
	ProfileID    *int     `json:"profileId"`
	ProfileIDAlt *int     `json:"profile_id"`
	Systolic     int      `json:"systolic" binding:"required"`
	Diastolic    int      `json:"diastolic" binding:"required"`
	HeartRate    *int     `json:"heartRate"`
	MeasuredAt   *string  `json:"measuredAt"`
	Tags         []string `json:"tags"`
	Note         string   `json:"note"`
	Arm          string   `json:"arm"`
	Posture      string   `json:"posture"`
	OCRLogID     *int     `json:"ocrLogId"`
}

func (r CreateRecordRequest) requestedProfileID(c *gin.Context) int {
	if r.ProfileID != nil && *r.ProfileID > 0 {
		return *r.ProfileID
	}
	if r.ProfileIDAlt != nil && *r.ProfileIDAlt > 0 {
		return *r.ProfileIDAlt
	}
	return QueryProfileIDParam(c)
}

type BPEvaluation struct {
	Level             int    `json:"level"`
	Label             string `json:"label"`
	Color             string `json:"color"`
	IsCritical        bool   `json:"is_critical"`
	IsHypotension     bool   `json:"is_hypotension"`
	PulsePressure     int    `json:"pulse_pressure"`
	HighPulsePressure bool   `json:"high_pulse_pressure"`
	Advice            string `json:"advice"`
}

func resolveTargets(profile *HealthProfile) (sysHigh, diaHigh, sysLow, diaLow int) {
	sysHigh, diaHigh, sysLow, diaLow = 135, 85, 90, 60
	if profile == nil {
		return
	}
	if profile.TargetSysHigh > 0 {
		sysHigh = profile.TargetSysHigh
	}
	if profile.TargetDiaHigh > 0 {
		diaHigh = profile.TargetDiaHigh
	}
	if profile.TargetSysLow > 0 {
		sysLow = profile.TargetSysLow
	}
	if profile.TargetDiaLow > 0 {
		diaLow = profile.TargetDiaLow
	}
	return
}

func evaluateBPRecord(sys, dia int, profile *HealthProfile) BPEvaluation {
	sysHigh, diaHigh, sysLow, diaLow := resolveTargets(profile)
	pp := sys - dia
	highPP := pp > 60
	isCritical := sys >= 180 || dia >= 110
	isHypo := !isCritical && (sys < sysLow || dia < diaLow)

	if isCritical {
		return BPEvaluation{
			Level:             3,
			Label:             "危急偏高",
			Color:             "#cf1322",
			IsCritical:        true,
			IsHypotension:     false,
			PulsePressure:     pp,
			HighPulsePressure: highPP,
			Advice:            "血压显著升高，请立即坐下安静休息5分钟后复测；如伴有胸痛、胸闷、剧烈头痛、视物模糊或肢体麻木，请立即就医或拨打120。",
		}
	}

	if isHypo {
		advice := fmt.Sprintf("血压低于您的安全下限（%d/%d mmHg），起身请放慢动作以防头晕跌倒；若伴有头晕乏力请平卧休息并联系家人或医生，切勿自行加服降压药。", sysLow, diaLow)
		if sys >= sysHigh {
			advice = fmt.Sprintf("舒张压低于安全下限（%d mmHg）且脉压差偏大（%d mmHg），建议静坐5分钟后复测并向医生反馈。", diaLow, pp)
		}
		return BPEvaluation{
			Level:             -2,
			Label:             "偏低预警",
			Color:             "#722ed1",
			IsCritical:        false,
			IsHypotension:     true,
			PulsePressure:     pp,
			HighPulsePressure: highPP,
			Advice:            advice,
		}
	}

	var eval BPEvaluation
	switch {
	case sys >= 160 || dia >= 100:
		eval = BPEvaluation{
			Level:             2,
			Label:             "中度偏高",
			Color:             "#fa541c",
			PulsePressure:     pp,
			HighPulsePressure: highPP,
			Advice:            "血压中度偏高，建议静坐休息5分钟后复测确认，核对今日是否按时服药，并尽快预约复诊评估降压方案。",
		}
	case sys >= sysHigh || dia >= diaHigh:
		advice := fmt.Sprintf("超出个人控压目标（<%d/%d mmHg），建议清淡减盐、规律作息并继续观察变化。", sysHigh, diaHigh)
		if sys < sysHigh && dia >= diaHigh {
			advice = fmt.Sprintf("舒张压（低压）超出目标（<%d mmHg），中青年常见于熬夜、压力大或偏咸饮食，建议调整作息并持续监测。", diaHigh)
		}
		eval = BPEvaluation{
			Level:             1,
			Label:             "轻度偏高",
			Color:             "#d48806",
			PulsePressure:     pp,
			HighPulsePressure: highPP,
			Advice:            advice,
		}
	case sys >= 120 || dia >= 80:
		eval = BPEvaluation{
			Level:             0,
			Label:             "达标正常高值",
			Color:             "#1677ff",
			PulsePressure:     pp,
			HighPulsePressure: highPP,
			Advice:            fmt.Sprintf("处于个人控压目标（<%d/%d mmHg）内，请继续保持低盐饮食和规律监测。", sysHigh, diaHigh),
		}
	default:
		eval = BPEvaluation{
			Level:             -1,
			Label:             "正常达标",
			Color:             "#389e0d",
			PulsePressure:     pp,
			HighPulsePressure: highPP,
			Advice:            "血压控制理想，请继续保持健康作息与规律测量习惯。",
		}
	}

	if highPP {
		eval.Advice += fmt.Sprintf(" 另提示：脉压差偏大（%d mmHg），复诊时可一并告知医生。", pp)
	}
	return eval
}

func normalizeArm(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "unknown"
	}
	switch strings.ToLower(s) {
	case "left", "左臂", "左手":
		return "left"
	case "right", "右臂", "右手":
		return "right"
	case "unknown", "未指定":
		return "unknown"
	default:
		r := []rune(s)
		if len(r) > 20 {
			return string(r[:20])
		}
		return s
	}
}

func normalizePosture(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "sitting"
	}
	switch strings.ToLower(s) {
	case "sitting", "坐姿", "坐位":
		return "sitting"
	case "lying", "卧姿", "卧位":
		return "lying"
	case "standing", "站姿", "立位":
		return "standing"
	default:
		r := []rune(s)
		if len(r) > 20 {
			return string(r[:20])
		}
		return s
	}
}

func writeProfileAccessError(c *gin.Context, err error) {
	if err == nil {
		return
	}
	if errors.Is(err, ErrProfileNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if errors.Is(err, ErrProfileForbidden) {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "not found") || strings.Contains(msg, "不存在"):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case strings.Contains(msg, "forbidden") || strings.Contains(msg, "denied") ||
		strings.Contains(msg, "permission") || strings.Contains(msg, "read-only") ||
		strings.Contains(msg, "无权") || strings.Contains(msg, "只读"):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法访问健康档案"})
	}
}

func parseTagsJSON(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}
	}
	if strings.HasPrefix(trimmed, "[") {
		var parsed []string
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			out := make([]string, 0, len(parsed))
			for _, item := range parsed {
				if t := strings.TrimSpace(item); t != "" {
					out = append(out, t)
				}
			}
			return out
		}
	}
	parts := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ',' || r == '，'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func GetRecords(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	ctx := context.Background()
	profile, err := ResolveProfileAccess(ctx, openid, QueryProfileIDParam(c), false)
	if err != nil {
		writeProfileAccessError(c, err)
		return
	}

	// Build dynamic WHERE filters
	where := "WHERE profile_id = $1"
	args := []interface{}{profile.ID}
	argIdx := 2

	fromRaw := strings.TrimSpace(c.Query("from"))
	toRaw := strings.TrimSpace(c.Query("to"))
	daysRaw := strings.TrimSpace(c.Query("days"))

	if fromRaw != "" {
		if t, err := time.ParseInLocation("2006-01-02", fromRaw, utils.ChinaLoc); err == nil {
			where += fmt.Sprintf(" AND measured_at >= $%d", argIdx)
			args = append(args, t)
			argIdx++
		}
	} else if daysRaw != "" {
		if days, err := strconv.Atoi(daysRaw); err == nil && days > 0 {
			if days > 3650 {
				days = 3650
			}
			since := utils.NowCST().AddDate(0, 0, -days)
			where += fmt.Sprintf(" AND measured_at >= $%d", argIdx)
			args = append(args, since)
			argIdx++
		}
	}

	if toRaw != "" {
		if t, err := time.ParseInLocation("2006-01-02", toRaw, utils.ChinaLoc); err == nil {
			where += fmt.Sprintf(" AND measured_at < $%d", argIdx)
			args = append(args, t.AddDate(0, 0, 1))
			argIdx++
		}
	}

	limit := 200
	if lRaw := strings.TrimSpace(c.Query("limit")); lRaw != "" {
		if v, err := strconv.Atoi(lRaw); err == nil && v > 0 {
			limit = v
		}
	}
	if limit > 1000 {
		limit = 1000
	}

	offset := 0
	if oRaw := strings.TrimSpace(c.Query("offset")); oRaw != "" {
		if v, err := strconv.Atoi(oRaw); err == nil && v >= 0 {
			offset = v
		}
	}

	var total int
	if err := db.Pool.QueryRow(ctx, "SELECT COUNT(*) FROM bp_records "+where, args...).Scan(&total); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Database count error: " + err.Error()})
		return
	}

	query := fmt.Sprintf(`
		SELECT id, user_id, profile_id, systolic, diastolic, heart_rate, measured_at,
		       COALESCE(tags, '[]'), COALESCE(note, ''), COALESCE(arm, 'unknown'), COALESCE(posture, 'sitting'), created_at
		FROM bp_records %s
		ORDER BY measured_at DESC
		LIMIT $%d OFFSET $%d`, where, argIdx, argIdx+1)
	queryArgs := append(append([]interface{}{}, args...), limit, offset)

	rows, err := db.Pool.Query(ctx, query, queryArgs...)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Database query error: " + err.Error()})
		return
	}
	defer rows.Close()

	records := make([]BPRecord, 0)
	for rows.Next() {
		var r BPRecord
		if err := rows.Scan(&r.ID, &r.UserID, &r.ProfileID, &r.Systolic, &r.Diastolic, &r.HeartRate,
			&r.MeasuredAt, &r.Tags, &r.Note, &r.Arm, &r.Posture, &r.CreatedAt); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Scan error: " + err.Error()})
			return
		}
		r.MeasuredAt = utils.ToCST(r.MeasuredAt)
		r.CreatedAt = utils.ToCST(r.CreatedAt)
		records = append(records, r)
	}

	c.JSON(http.StatusOK, gin.H{
		"data":       records,
		"total":      total,
		"has_more":   offset+len(records) < total,
		"profile_id": profile.ID,
	})
}

func CreateRecord(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req CreateRecordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填写完整的收缩压与舒张压"})
		return
	}

	// Validate blood pressure ranges
	if req.Systolic < 60 || req.Systolic > 300 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "收缩压范围应在 60-300 mmHg"})
		return
	}
	if req.Diastolic < 30 || req.Diastolic > 200 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "舒张压范围应在 30-200 mmHg"})
		return
	}
	if req.Systolic <= req.Diastolic {
		c.JSON(http.StatusBadRequest, gin.H{"error": "收缩压应大于舒张压"})
		return
	}
	if req.HeartRate != nil && (*req.HeartRate < 20 || *req.HeartRate > 300) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "心率范围应在 20-300 bpm"})
		return
	}

	ctx := context.Background()
	profile, err := ResolveProfileAccess(ctx, openid, req.requestedProfileID(c), true)
	if err != nil {
		writeProfileAccessError(c, err)
		return
	}

	measuredAt := utils.ParseMeasuredAt(req.MeasuredAt)
	tags := req.Tags
	if tags == nil {
		tags = []string{}
	}
	tagsJSON, _ := json.Marshal(tags)
	arm := normalizeArm(req.Arm)
	posture := normalizePosture(req.Posture)

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)

	// Check daily anti-abuse quota inside transaction
	allowed, used, limit, err := checkQuota(ctx, openid, "data")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check quota"})
		return
	}
	if !allowed {
		c.JSON(http.StatusForbidden, gin.H{"error": "今日记录次数已达保护上限，明天可继续记录", "used": used, "limit": limit})
		return
	}

	ownerOpenID := profile.OwnerOpenID
	if ownerOpenID == "" {
		ownerOpenID = openid
	}

	var recordID int
	err = tx.QueryRow(ctx,
		`INSERT INTO bp_records (user_id, profile_id, systolic, diastolic, heart_rate, measured_at, tags, note, arm, posture)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id`,
		ownerOpenID, profile.ID, req.Systolic, req.Diastolic, req.HeartRate,
		measuredAt, string(tagsJSON), req.Note, arm, posture).Scan(&recordID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	if req.OCRLogID != nil {
		finalResult, _ := json.Marshal(map[string]interface{}{
			"systolic":  req.Systolic,
			"diastolic": req.Diastolic,
			"heartRate": req.HeartRate,
		})
		_, err = tx.Exec(ctx,
			`UPDATE ocr_logs SET record_id = $1, final_result = $2 WHERE id = $3 AND user_id = $4`,
			recordID, string(finalResult), *req.OCRLogID, openid)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	eval := evaluateBPRecord(req.Systolic, req.Diastolic, profile)
	if eval.IsCritical || eval.IsHypotension {
		profileCopy := *profile
		go NotifyCaregiversOnCritical(context.Background(), &profileCopy, req.Systolic, req.Diastolic, eval.IsHypotension)
	}

	// Log analytics event
	_, _ = db.Pool.Exec(ctx,
		`INSERT INTO analytics_events (user_id, event_type) VALUES ($1, 'create_record')`, openid)

	c.JSON(http.StatusOK, gin.H{
		"id":         recordID,
		"profile_id": profile.ID,
		"message":    "记录成功",
		"evaluation": eval,
	})
}

func GetRecord(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}

	ctx := context.Background()
	var r BPRecord
	err = db.Pool.QueryRow(ctx,
		`SELECT id, user_id, profile_id, systolic, diastolic, heart_rate, measured_at,
		        COALESCE(tags, '[]'), COALESCE(note, ''), COALESCE(arm, 'unknown'), COALESCE(posture, 'sitting'), created_at
		 FROM bp_records WHERE id = $1`, id).
		Scan(&r.ID, &r.UserID, &r.ProfileID, &r.Systolic, &r.Diastolic, &r.HeartRate,
			&r.MeasuredAt, &r.Tags, &r.Note, &r.Arm, &r.Posture, &r.CreatedAt)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Record not found"})
		return
	}

	if r.ProfileID != nil && *r.ProfileID > 0 {
		if _, err := ResolveProfileAccess(ctx, openid, *r.ProfileID, false); err != nil {
			writeProfileAccessError(c, err)
			return
		}
	} else if r.UserID != openid {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权查看该记录"})
		return
	}

	r.MeasuredAt = utils.ToCST(r.MeasuredAt)
	r.CreatedAt = utils.ToCST(r.CreatedAt)
	c.JSON(http.StatusOK, gin.H{"data": r})
}

func UpdateRecord(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}

	var req CreateRecordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填写完整的收缩压与舒张压"})
		return
	}
	if req.Systolic < 60 || req.Systolic > 300 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "收缩压范围应在 60-300 mmHg"})
		return
	}
	if req.Diastolic < 30 || req.Diastolic > 200 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "舒张压范围应在 30-200 mmHg"})
		return
	}
	if req.Systolic <= req.Diastolic {
		c.JSON(http.StatusBadRequest, gin.H{"error": "收缩压应大于舒张压"})
		return
	}
	if req.HeartRate != nil && (*req.HeartRate < 20 || *req.HeartRate > 300) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "心率范围应在 20-300 bpm"})
		return
	}

	ctx := context.Background()
	var recordOwner string
	var recordProfileID *int
	var existingArm, existingPosture string
	err = db.Pool.QueryRow(ctx,
		`SELECT user_id, profile_id, COALESCE(arm, 'unknown'), COALESCE(posture, 'sitting')
		 FROM bp_records WHERE id = $1`, id).
		Scan(&recordOwner, &recordProfileID, &existingArm, &existingPosture)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Record not found"})
		return
	}

	var profile *HealthProfile
	if recordProfileID != nil && *recordProfileID > 0 {
		profile, err = ResolveProfileAccess(ctx, openid, *recordProfileID, true)
		if err != nil {
			writeProfileAccessError(c, err)
			return
		}
	} else if recordOwner != openid {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权修改该记录"})
		return
	}

	measuredAt := utils.ParseMeasuredAt(req.MeasuredAt)
	tags := req.Tags
	if tags == nil {
		tags = []string{}
	}
	tagsJSON, _ := json.Marshal(tags)

	arm := existingArm
	if strings.TrimSpace(req.Arm) != "" {
		arm = normalizeArm(req.Arm)
	}
	posture := existingPosture
	if strings.TrimSpace(req.Posture) != "" {
		posture = normalizePosture(req.Posture)
	}

	result, err := db.Pool.Exec(ctx, `
		UPDATE bp_records
		SET systolic = $1, diastolic = $2, heart_rate = $3, measured_at = $4,
		    tags = $5, note = $6, arm = $7, posture = $8, updated_at = NOW()
		WHERE id = $9
	`, req.Systolic, req.Diastolic, req.HeartRate, measuredAt, string(tagsJSON), req.Note, arm, posture, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新失败"})
		return
	}
	if result.RowsAffected() == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Record not found or permission denied"})
		return
	}

	eval := evaluateBPRecord(req.Systolic, req.Diastolic, profile)
	c.JSON(http.StatusOK, gin.H{
		"id":         id,
		"message":    "记录更新成功",
		"evaluation": eval,
	})
}

func DeleteRecord(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}

	ctx := context.Background()
	var recordOwner string
	var recordProfileID *int
	err = db.Pool.QueryRow(ctx,
		`SELECT user_id, profile_id FROM bp_records WHERE id = $1`, id).
		Scan(&recordOwner, &recordProfileID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Record not found"})
		return
	}

	if recordProfileID != nil && *recordProfileID > 0 {
		if _, err := ResolveProfileAccess(ctx, openid, *recordProfileID, true); err != nil {
			writeProfileAccessError(c, err)
			return
		}
	} else if recordOwner != openid {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权删除该记录"})
		return
	}

	result, err := db.Pool.Exec(ctx, `DELETE FROM bp_records WHERE id = $1`, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if result.RowsAffected() == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Record not found or permission denied"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "记录已删除"})
}
