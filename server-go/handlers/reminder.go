package handlers

import (
	"context"
	"net/http"

	"bbflow-server/config"
	"bbflow-server/db"
	"bbflow-server/logging"

	"github.com/gin-gonic/gin"
)

type ReminderPrefsResponse struct {
	MedRemindersEnabled     bool   `json:"med_reminders_enabled"`
	MeasureRemindersEnabled bool   `json:"measure_reminders_enabled"`
	MeasureReminderTime     string `json:"measure_reminder_time"`
	TemplateID              string `json:"template_id"`
	SubscribeQuota          int    `json:"subscribe_quota"`
}

func getUserSubscribeQuota(ctx context.Context, openid string) int {
	var quota int
	_ = db.Pool.QueryRow(ctx,
		`SELECT COALESCE(subscribe_quota, 0) FROM users WHERE openid = $1`, openid).Scan(&quota)
	if quota < 0 {
		return 0
	}
	return quota
}

func GetReminderPrefs(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	ctx := context.Background()
	subscribeQuota := getUserSubscribeQuota(ctx, openid)

	var medEnabled, measureEnabled bool
	var measureTime string
	err := db.Pool.QueryRow(ctx, `
SELECT COALESCE(med_reminders_enabled, false), COALESCE(measure_reminders_enabled, false),
       COALESCE(measure_reminder_time, '08:00')
FROM reminder_prefs WHERE user_id = $1
`, openid).Scan(&medEnabled, &measureEnabled, &measureTime)
	if err != nil {
		c.JSON(http.StatusOK, ReminderPrefsResponse{
			MedRemindersEnabled:     false,
			MeasureRemindersEnabled: false,
			MeasureReminderTime:     "08:00",
			TemplateID:              config.AppConfig.SubscribeMedTemplateID,
			SubscribeQuota:          subscribeQuota,
		})
		return
	}

	c.JSON(http.StatusOK, ReminderPrefsResponse{
		MedRemindersEnabled:     medEnabled,
		MeasureRemindersEnabled: measureEnabled,
		MeasureReminderTime:     measureTime,
		TemplateID:              config.AppConfig.SubscribeMedTemplateID,
		SubscribeQuota:          subscribeQuota,
	})
}

func UpdateReminderPrefs(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}
	logger := logging.FromGin(c)

	var req struct {
		MedRemindersEnabled     *bool  `json:"med_reminders_enabled"`
		MeasureRemindersEnabled *bool  `json:"measure_reminders_enabled"`
		MeasureReminderTime     string `json:"measure_reminder_time"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}

	ctx := context.Background()
	medEnabled := false
	measureEnabled := false
	measureTime := "08:00"
	_ = db.Pool.QueryRow(ctx, `
SELECT COALESCE(med_reminders_enabled, false), COALESCE(measure_reminders_enabled, false),
       COALESCE(measure_reminder_time, '08:00') FROM reminder_prefs WHERE user_id = $1
`, openid).Scan(&medEnabled, &measureEnabled, &measureTime)

	if req.MedRemindersEnabled != nil {
		medEnabled = *req.MedRemindersEnabled
	}
	if req.MeasureRemindersEnabled != nil {
		measureEnabled = *req.MeasureRemindersEnabled
	}
	if req.MeasureReminderTime != "" {
		measureTime = req.MeasureReminderTime
	}

	_, err := db.Pool.Exec(ctx, `
INSERT INTO reminder_prefs (user_id, med_reminders_enabled, measure_reminders_enabled, measure_reminder_time, updated_at)
VALUES ($1, $2, $3, $4, NOW())
ON CONFLICT (user_id) DO UPDATE SET
  med_reminders_enabled = EXCLUDED.med_reminders_enabled,
  measure_reminders_enabled = EXCLUDED.measure_reminders_enabled,
  measure_reminder_time = EXCLUDED.measure_reminder_time,
  updated_at = NOW()
`, openid, medEnabled, measureEnabled, measureTime)
	if err != nil {
		logger.Error("failed to update reminder prefs", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存失败"})
		return
	}

	subscribeQuota := getUserSubscribeQuota(ctx, openid)

	c.JSON(http.StatusOK, ReminderPrefsResponse{
		MedRemindersEnabled:     medEnabled,
		MeasureRemindersEnabled: measureEnabled,
		MeasureReminderTime:     measureTime,
		TemplateID:              config.AppConfig.SubscribeMedTemplateID,
		SubscribeQuota:          subscribeQuota,
	})
}

// GrantSubscribeQuota increments users.subscribe_quota after the user accepts a WeChat one-time subscribe message prompt.
func GrantSubscribeQuota(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}
	logger := logging.FromGin(c)

	var req struct {
		Count int `json:"count"`
	}
	_ = c.ShouldBindJSON(&req)

	count := req.Count
	if count <= 0 {
		count = 1
	}
	if count > 5 {
		count = 5
	}

	var newQuota int
	err := db.Pool.QueryRow(context.Background(), `
		UPDATE users
		SET subscribe_quota = COALESCE(subscribe_quota, 0) + $1
		WHERE openid = $2
		RETURNING subscribe_quota
	`, count, openid).Scan(&newQuota)
	if err != nil {
		logger.Error("failed to increment subscribe quota", "openid", openid, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新提醒额度失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"subscribe_quota": newQuota,
		"added":           count,
		"message":         "提醒额度已更新",
	})
}
