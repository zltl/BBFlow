package handlers

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bbflow-server/db"
	"bbflow-server/logging"
	"bbflow-server/utils"

	"github.com/gin-gonic/gin"
)

// ExportUserData exports user or profile health data as JSON (CST timestamps).
func ExportUserData(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	ctx := context.Background()
	reqProfileID := QueryProfileIDParam(c)
	var profile *HealthProfile
	if reqProfileID > 0 {
		var err error
		profile, err = ResolveProfileAccess(ctx, openid, reqProfileID, false)
		if err != nil {
			writeProfileAccessError(c, err)
			return
		}
	} else {
		_, _ = EnsureDefaultProfile(ctx, openid)
	}

	// Fetch user info
	var nickname, avatarURL *string
	var createdAt time.Time
	_ = db.Pool.QueryRow(ctx,
		`SELECT nickname, avatar_url, created_at FROM users WHERE openid = $1`,
		openid).Scan(&nickname, &avatarURL, &createdAt)

	// Fetch BP records
	var recQuery string
	var recArg interface{}
	if profile != nil {
		recQuery = `SELECT id, profile_id, systolic, diastolic, heart_rate, measured_at, COALESCE(tags, '[]'), COALESCE(note, ''), COALESCE(arm, 'unknown'), COALESCE(posture, 'sitting'), created_at
		            FROM bp_records WHERE profile_id = $1 ORDER BY measured_at DESC`
		recArg = profile.ID
	} else {
		recQuery = `SELECT id, profile_id, systolic, diastolic, heart_rate, measured_at, COALESCE(tags, '[]'), COALESCE(note, ''), COALESCE(arm, 'unknown'), COALESCE(posture, 'sitting'), created_at
		            FROM bp_records WHERE user_id = $1 ORDER BY measured_at DESC`
		recArg = openid
	}

	rows, err := db.Pool.Query(ctx, recQuery, recArg)
	if err != nil {
		log.Error("failed to export records", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Export failed"})
		return
	}
	defer rows.Close()

	type exportRecord struct {
		ID         int       `json:"id"`
		ProfileID  *int      `json:"profile_id"`
		Systolic   int       `json:"systolic"`
		Diastolic  int       `json:"diastolic"`
		HeartRate  *int      `json:"heart_rate"`
		MeasuredAt time.Time `json:"measured_at"`
		Tags       []string  `json:"tags"`
		Note       string    `json:"note"`
		Arm        string    `json:"arm"`
		Posture    string    `json:"posture"`
		CreatedAt  time.Time `json:"created_at"`
	}

	records := make([]exportRecord, 0)
	for rows.Next() {
		var r exportRecord
		var rawTags string
		if err := rows.Scan(&r.ID, &r.ProfileID, &r.Systolic, &r.Diastolic, &r.HeartRate,
			&r.MeasuredAt, &rawTags, &r.Note, &r.Arm, &r.Posture, &r.CreatedAt); err != nil {
			continue
		}
		r.MeasuredAt = utils.ToCST(r.MeasuredAt)
		r.CreatedAt = utils.ToCST(r.CreatedAt)
		r.Tags = parseTagsJSON(rawTags)
		records = append(records, r)
	}

	// Fetch medications
	var medQuery string
	var medArg interface{}
	if profile != nil {
		medQuery = `SELECT id, name, COALESCE(brand_name, ''), COALESCE(dosage, ''), COALESCE(frequency, ''), COALESCE(schedule_times, ''), COALESCE(reminder_time, ''), is_active, created_at
		            FROM medications WHERE profile_id = $1 ORDER BY created_at DESC`
		medArg = profile.ID
	} else {
		medQuery = `SELECT id, name, COALESCE(brand_name, ''), COALESCE(dosage, ''), COALESCE(frequency, ''), COALESCE(schedule_times, ''), COALESCE(reminder_time, ''), is_active, created_at
		            FROM medications WHERE user_id = $1 ORDER BY created_at DESC`
		medArg = openid
	}

	type exportMed struct {
		ID            int       `json:"id"`
		Name          string    `json:"name"`
		BrandName     string    `json:"brand_name"`
		Dosage        string    `json:"dosage"`
		Frequency     string    `json:"frequency"`
		ScheduleTimes []string  `json:"schedule_times"`
		IsActive      bool      `json:"is_active"`
		CreatedAt     time.Time `json:"created_at"`
	}

	meds := make([]exportMed, 0)
	if medRows, mErr := db.Pool.Query(ctx, medQuery, medArg); mErr == nil {
		defer medRows.Close()
		for medRows.Next() {
			var m exportMed
			var schedJSON, remTime string
			if err := medRows.Scan(&m.ID, &m.Name, &m.BrandName, &m.Dosage, &m.Frequency, &schedJSON, &remTime, &m.IsActive, &m.CreatedAt); err != nil {
				continue
			}
			m.ScheduleTimes = parseScheduleTimes(schedJSON, remTime)
			m.CreatedAt = utils.ToCST(m.CreatedAt)
			meds = append(meds, m)
		}
	}

	export := map[string]interface{}{
		"exported_at": utils.NowCST().Format(time.RFC3339),
		"user": map[string]interface{}{
			"nickname":   nickname,
			"avatar_url": avatarURL,
			"created_at": utils.ToCST(createdAt),
		},
		"bp_records":   records,
		"medications":  meds,
		"record_count": len(records),
	}
	if profile != nil {
		export["profile"] = profile
	}

	_, _ = db.Pool.Exec(ctx,
		`INSERT INTO analytics_events (user_id, event_type) VALUES ($1, 'data_export')`, openid)

	log.Info("user data exported", "openid", openid, "records", len(records))

	c.Header("Content-Disposition", "attachment; filename=bbflow-export.json")
	c.JSON(http.StatusOK, export)
}

// ExportUserDataCSV exports BP records as RFC 4180 compliant CSV formatted in CST.
func ExportUserDataCSV(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	ctx := context.Background()
	reqProfileID := QueryProfileIDParam(c)
	var query string
	var arg interface{}
	if reqProfileID > 0 {
		profile, err := ResolveProfileAccess(ctx, openid, reqProfileID, false)
		if err != nil {
			writeProfileAccessError(c, err)
			return
		}
		query = `SELECT systolic, diastolic, heart_rate, measured_at, COALESCE(arm, 'unknown'), COALESCE(tags, '[]'), COALESCE(note, '')
		         FROM bp_records WHERE profile_id = $1 ORDER BY measured_at DESC`
		arg = profile.ID
	} else {
		_, _ = EnsureDefaultProfile(ctx, openid)
		query = `SELECT systolic, diastolic, heart_rate, measured_at, COALESCE(arm, 'unknown'), COALESCE(tags, '[]'), COALESCE(note, '')
		         FROM bp_records WHERE user_id = $1 ORDER BY measured_at DESC`
		arg = openid
	}

	rows, err := db.Pool.Query(ctx, query, arg)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Export failed"})
		return
	}
	defer rows.Close()

	var sb strings.Builder
	sb.WriteString("\xEF\xBB\xBF") // UTF-8 BOM for Excel compatibility
	sb.WriteString("日期,时间,收缩压,舒张压,心率,手臂,标签,备注\n")

	for rows.Next() {
		var systolic, diastolic int
		var heartRate *int
		var measuredAt time.Time
		var arm, rawTags, note string
		if err := rows.Scan(&systolic, &diastolic, &heartRate, &measuredAt, &arm, &rawTags, &note); err != nil {
			continue
		}

		cstTime := utils.ToCST(measuredAt)
		hr := ""
		if heartRate != nil && *heartRate > 0 {
			hr = strconv.Itoa(*heartRate)
		}

		armLabel := ""
		switch arm {
		case "left":
			armLabel = "左臂"
		case "right":
			armLabel = "右臂"
		}

		tagsJoined := strings.Join(parseTagsJSON(rawTags), "、")

		sb.WriteString(cstTime.Format("2006-01-02"))
		sb.WriteByte(',')
		sb.WriteString(cstTime.Format("15:04"))
		sb.WriteByte(',')
		sb.WriteString(strconv.Itoa(systolic))
		sb.WriteByte(',')
		sb.WriteString(strconv.Itoa(diastolic))
		sb.WriteByte(',')
		sb.WriteString(hr)
		sb.WriteByte(',')
		sb.WriteString(escapeCsv(armLabel))
		sb.WriteByte(',')
		sb.WriteString(escapeCsv(tagsJoined))
		sb.WriteByte(',')
		sb.WriteString(escapeCsv(note))
		sb.WriteByte('\n')
	}

	c.Header("Content-Disposition", "attachment; filename=bbflow-records.csv")
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.String(http.StatusOK, sb.String())
}

func intToStr(v int) string {
	return strconv.Itoa(v)
}

func escapeCsv(s string) string {
	if strings.ContainsAny(s, ",\"\n\r") {
		return "\"" + strings.ReplaceAll(s, "\"", "\"\"") + "\""
	}
	return s
}

// DeleteAccount deletes all user data, family profiles/care bindings, and the user account cleanly.
func DeleteAccount(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	ctx := context.Background()
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to start transaction"})
		return
	}
	defer tx.Rollback(ctx)

	// Delete in strict FK dependency order before removing health_profiles and users
	tables := []struct {
		query string
		args  []interface{}
	}{
		{`DELETE FROM medication_logs WHERE user_id = $1 OR profile_id IN (SELECT id FROM health_profiles WHERE owner_openid = $1)`, []interface{}{openid}},
		{`DELETE FROM medications WHERE user_id = $1 OR profile_id IN (SELECT id FROM health_profiles WHERE owner_openid = $1)`, []interface{}{openid}},
		{`DELETE FROM ticket_messages WHERE ticket_id IN (SELECT id FROM support_tickets WHERE user_id = $1)`, []interface{}{openid}},
		{`DELETE FROM support_tickets WHERE user_id = $1`, []interface{}{openid}},
		{`DELETE FROM share_access_logs WHERE token IN (SELECT token FROM share_tokens WHERE user_id = $1)`, []interface{}{openid}},
		{`DELETE FROM share_tokens WHERE user_id = $1 OR profile_id IN (SELECT id FROM health_profiles WHERE owner_openid = $1)`, []interface{}{openid}},
		{`DELETE FROM ocr_logs WHERE user_id = $1`, []interface{}{openid}},
		{`DELETE FROM bp_records WHERE user_id = $1 OR profile_id IN (SELECT id FROM health_profiles WHERE owner_openid = $1)`, []interface{}{openid}},
		{`DELETE FROM feedbacks WHERE user_id = $1`, []interface{}{openid}},
		{`DELETE FROM reminder_dispatches WHERE user_id = $1`, []interface{}{openid}},
		{`DELETE FROM reminder_prefs WHERE user_id = $1`, []interface{}{openid}},
		{`DELETE FROM data_exports WHERE user_id = $1`, []interface{}{openid}},
		{`DELETE FROM analytics_events WHERE user_id = $1`, []interface{}{openid}},
		{`DELETE FROM idempotency_keys WHERE user_id = $1`, []interface{}{openid}},
		{`DELETE FROM care_invite_codes WHERE creator_openid = $1 OR used_by = $1 OR profile_id IN (SELECT id FROM health_profiles WHERE owner_openid = $1)`, []interface{}{openid}},
		{`DELETE FROM care_bindings WHERE caregiver_openid = $1 OR profile_id IN (SELECT id FROM health_profiles WHERE owner_openid = $1)`, []interface{}{openid}},
		{`DELETE FROM health_profiles WHERE owner_openid = $1`, []interface{}{openid}},
		{`DELETE FROM users WHERE openid = $1`, []interface{}{openid}},
	}

	for _, t := range tables {
		if _, err := tx.Exec(ctx, t.query, t.args...); err != nil {
			log.Error("failed to delete user data", "table", t.query, "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete account"})
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to commit deletion"})
		return
	}

	log.Info("account deleted", "openid", openid)
	c.JSON(http.StatusOK, gin.H{"message": "账号已删除，所有数据已清除"})
}
