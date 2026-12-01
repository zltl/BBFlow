package reminder

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"bbflow-server/config"
	"bbflow-server/db"
	"bbflow-server/utils"
)

// StartScheduler runs a background loop that sends medication / measure reminders in CST.
func StartScheduler(ctx context.Context) {
	ticker := time.NewTicker(60 * time.Second)
	go func() {
		defer ticker.Stop()
		runOnce()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runOnce()
			}
		}
	}()
	slog.Info("reminder scheduler started")
}

func runOnce() {
	templateID := config.AppConfig.SubscribeMedTemplateID
	if templateID == "" {
		return
	}
	now := utils.NowCST()
	minuteKey := now.Format("15:04")
	today := utils.TodayCST()

	dispatchMedReminders(templateID, today, minuteKey)
	dispatchMeasureReminders(templateID, today, minuteKey)
}

func medKey(medID *int) int {
	if medID == nil {
		return 0
	}
	return *medID
}

func alreadyDispatched(userID string, medID *int, reminderType, today, minuteKey string) bool {
	var exists bool
	err := db.Pool.QueryRow(context.Background(), `
SELECT EXISTS(
  SELECT 1 FROM reminder_dispatches
  WHERE user_id = $1
    AND reminder_type = $2
    AND dispatch_date = $3::date
    AND dispatch_minute = $4
    AND COALESCE(medication_id, 0) = $5
)
`, userID, reminderType, today, minuteKey, medKey(medID)).Scan(&exists)
	return err == nil && exists
}

func markDispatched(userID string, medID *int, reminderType, today, minuteKey string) {
	_, _ = db.Pool.Exec(context.Background(), `
INSERT INTO reminder_dispatches (user_id, medication_id, reminder_type, dispatch_date, dispatch_minute)
VALUES ($1, $2, $3, $4::date, $5)
ON CONFLICT DO NOTHING
`, userID, medKey(medID), reminderType, today, minuteKey)
}

func alreadyCheckedInSlot(medID int, today, slot string) bool {
	var exists bool
	err := db.Pool.QueryRow(context.Background(), `
SELECT EXISTS(
  SELECT 1 FROM medication_logs
  WHERE medication_id = $1 AND planned_date = $2 AND planned_slot = $3
)
`, medID, today, slot).Scan(&exists)
	return err == nil && exists
}

func decrementSubscribeQuota(userID string) {
	_, _ = db.Pool.Exec(context.Background(),
		`UPDATE users SET subscribe_quota = GREATEST(COALESCE(subscribe_quota, 0) - 1, 0) WHERE openid = $1`,
		userID)
}

func clearSubscribeQuota(userID string) {
	_, _ = db.Pool.Exec(context.Background(),
		`UPDATE users SET subscribe_quota = 0 WHERE openid = $1`,
		userID)
}

func parseReminderSlots(scheduleJSON, fallbackTime string) []string {
	trimmed := strings.TrimSpace(scheduleJSON)
	if trimmed != "" && strings.HasPrefix(trimmed, "[") {
		var slots []string
		if err := json.Unmarshal([]byte(trimmed), &slots); err == nil {
			out := make([]string, 0, len(slots))
			for _, s := range slots {
				if v := strings.TrimSpace(s); v != "" {
					out = append(out, v)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	if ft := strings.TrimSpace(fallbackTime); ft != "" {
		return []string{ft}
	}
	return nil
}

func slotMatches(slots []string, minuteKey string) bool {
	for _, s := range slots {
		if s == minuteKey {
			return true
		}
	}
	return false
}

func dispatchMedReminders(templateID, today, minuteKey string) {
	rows, err := db.Pool.Query(context.Background(), `
SELECT m.id, m.user_id, m.name, COALESCE(m.dosage, ''), COALESCE(m.reminder_time, ''), COALESCE(m.schedule_times, ''), COALESCE(u.subscribe_quota, 0)
FROM medications m
JOIN reminder_prefs p ON p.user_id = m.user_id
JOIN users u ON u.openid = m.user_id
WHERE m.is_active = true
  AND p.med_reminders_enabled = true
  AND COALESCE(u.subscribe_quota, 0) > 0
`)
	if err != nil {
		slog.Error("med reminder query failed", "error", err)
		return
	}
	defer rows.Close()

	quotaLeft := make(map[string]int)

	for rows.Next() {
		var medID, subQuota int
		var userID, name, dosage, reminderTime, scheduleJSON string
		if err := rows.Scan(&medID, &userID, &name, &dosage, &reminderTime, &scheduleJSON, &subQuota); err != nil {
			continue
		}

		slots := parseReminderSlots(scheduleJSON, reminderTime)
		if !slotMatches(slots, minuteKey) {
			continue
		}

		if _, tracked := quotaLeft[userID]; !tracked {
			quotaLeft[userID] = subQuota
		}
		if quotaLeft[userID] <= 0 {
			continue
		}

		if alreadyDispatched(userID, &medID, "medication", today, minuteKey) {
			continue
		}
		if alreadyCheckedInSlot(medID, today, minuteKey) {
			continue
		}

		thing1 := truncate(name, 20)
		timeStr := today + " " + minuteKey
		data := map[string]map[string]string{
			"thing1": {"value": thing1},
			"time2":  {"value": timeStr},
			"thing3": {"value": truncate("请按时服药并打卡", 20)},
		}
		if dosage != "" {
			data["thing3"] = map[string]string{"value": truncate("剂量 "+dosage+"，请打卡", 20)}
		}
		if err := utils.SendSubscribeMessage(userID, templateID, "pages/medications/index", data); err != nil {
			slog.Warn("med reminder send failed", "user", userID, "med", medID, "error", err)
			if strings.Contains(err.Error(), "43101") {
				clearSubscribeQuota(userID)
				quotaLeft[userID] = 0
			}
			continue
		}
		decrementSubscribeQuota(userID)
		quotaLeft[userID]--
		markDispatched(userID, &medID, "medication", today, minuteKey)
		slog.Info("med reminder sent", "user", userID, "medication_id", medID, "slot", minuteKey)
	}
}

func dispatchMeasureReminders(templateID, today, minuteKey string) {
	rows, err := db.Pool.Query(context.Background(), `
SELECT p.user_id, COALESCE(p.measure_reminder_time, '08:00'), COALESCE(u.subscribe_quota, 0)
FROM reminder_prefs p
JOIN users u ON u.openid = p.user_id
WHERE p.measure_reminders_enabled = true
  AND COALESCE(p.measure_reminder_time, '08:00') = $1
  AND COALESCE(u.subscribe_quota, 0) > 0
`, minuteKey)
	if err != nil {
		slog.Error("measure reminder query failed", "error", err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var userID, reminderTime string
		var subQuota int
		if err := rows.Scan(&userID, &reminderTime, &subQuota); err != nil {
			continue
		}
		if subQuota <= 0 {
			continue
		}
		if alreadyDispatched(userID, nil, "measure", today, minuteKey) {
			continue
		}
		data := map[string]map[string]string{
			"thing1": {"value": "血压测量提醒"},
			"time2":  {"value": today + " " + reminderTime},
			"thing3": {"value": "请安静休息后测量并记录"},
		}
		if err := utils.SendSubscribeMessage(userID, templateID, "pages/record/record", data); err != nil {
			slog.Warn("measure reminder send failed", "user", userID, "error", err)
			if strings.Contains(err.Error(), "43101") {
				clearSubscribeQuota(userID)
			}
			continue
		}
		decrementSubscribeQuota(userID)
		markDispatched(userID, nil, "measure", today, minuteKey)
		slog.Info("measure reminder sent", "user", userID)
	}
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
