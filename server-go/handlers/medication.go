package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bbflow-server/db"
	"bbflow-server/logging"
	"bbflow-server/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"
)

type MedicationRequest struct {
	ProfileID        *int     `json:"profileId"`
	ProfileIDAlt     *int     `json:"profile_id"`
	Name             string   `json:"name" binding:"required"`
	BrandName        string   `json:"brandName"`
	BrandNameAlt     string   `json:"brand_name"`
	Dosage           string   `json:"dosage"`
	Frequency        string   `json:"frequency"`
	ReminderTime     string   `json:"reminderTime"`
	ReminderTimeAlt  string   `json:"reminder_time"`
	ScheduleTimes    []string `json:"scheduleTimes"`
	ScheduleTimesAlt []string `json:"schedule_times"`
}

func (r MedicationRequest) requestedProfileID(c *gin.Context) int {
	if r.ProfileID != nil && *r.ProfileID > 0 {
		return *r.ProfileID
	}
	if r.ProfileIDAlt != nil && *r.ProfileIDAlt > 0 {
		return *r.ProfileIDAlt
	}
	return QueryProfileIDParam(c)
}

func (r MedicationRequest) effectiveBrandName() string {
	if s := strings.TrimSpace(r.BrandName); s != "" {
		return s
	}
	return strings.TrimSpace(r.BrandNameAlt)
}

func (r MedicationRequest) effectiveScheduleTimes() ([]string, string, string) {
	rawList := r.ScheduleTimes
	if len(rawList) == 0 {
		rawList = r.ScheduleTimesAlt
	}
	remTime := strings.TrimSpace(r.ReminderTime)
	if remTime == "" {
		remTime = strings.TrimSpace(r.ReminderTimeAlt)
	}
	slots := normalizeScheduleTimes(rawList, remTime)
	b, _ := json.Marshal(slots)
	return slots, slots[0], string(b)
}

type MedicationLogRequest struct {
	MedicationID   int    `json:"medicationId" binding:"required"`
	Skipped        bool   `json:"skipped"`
	Note           string `json:"note"`
	PlannedDate    string `json:"plannedDate"`
	PlannedDateAlt string `json:"planned_date"`
	PlannedSlot    string `json:"plannedSlot"`
	PlannedSlotAlt string `json:"planned_slot"`
}

type TodayMedSlot struct {
	Slot     string  `json:"slot"`
	Status   string  `json:"status"` // "pending" | "taken" | "skipped"
	LogID    *int    `json:"log_id"`
	ActionAt *string `json:"action_at"`
}

type MedicationItemResponse struct {
	ID            int            `json:"id"`
	ProfileID     *int           `json:"profile_id"`
	Name          string         `json:"name"`
	BrandName     string         `json:"brand_name"`
	Dosage        string         `json:"dosage"`
	Frequency     string         `json:"frequency"`
	ReminderTime  string         `json:"reminder_time"`
	ScheduleTimes []string       `json:"schedule_times"`
	IsActive      bool           `json:"is_active"`
	CreatedAt     time.Time      `json:"created_at"`
	TodaySlots    []TodayMedSlot `json:"today_slots"`
}

type MedicationAdherenceItem struct {
	MedicationID  int     `json:"medication_id"`
	Name          string  `json:"name"`
	BrandName     string  `json:"brand_name"`
	Dosage        string  `json:"dosage"`
	Frequency     string  `json:"frequency"`
	ExpectedCount int     `json:"expected_count"`
	TakenCount    int     `json:"taken_count"`
	SkippedCount  int     `json:"skipped_count"`
	TotalLogs     int     `json:"total_logs"`
	Rate          float64 `json:"adherence_rate"`
}

func normalizeScheduleTimes(schedule []string, reminderTime string) []string {
	seen := make(map[string]bool)
	slots := make([]string, 0, len(schedule))
	for _, raw := range schedule {
		s := strings.TrimSpace(raw)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		slots = append(slots, s)
	}
	if len(slots) == 0 && strings.TrimSpace(reminderTime) != "" {
		slots = append(slots, strings.TrimSpace(reminderTime))
	}
	if len(slots) == 0 {
		slots = []string{"08:00"}
	}
	return slots
}

func parseScheduleTimes(scheduleJSON, reminderTime string) []string {
	trimmed := strings.TrimSpace(scheduleJSON)
	if trimmed != "" && strings.HasPrefix(trimmed, "[") {
		var arr []string
		if err := json.Unmarshal([]byte(trimmed), &arr); err == nil {
			slots := normalizeScheduleTimes(arr, reminderTime)
			if len(slots) > 0 {
				return slots
			}
		}
	}
	return normalizeScheduleTimes(nil, reminderTime)
}

func computeMedicationAdherenceMetrics(slots []string, createdAt time.Time, nowCST time.Time, days int, takenCount int) (expectedCount int, rate float64) {
	if days < 1 {
		days = 1
	}
	slotsPerDay := len(slots)
	if slotsPerDay < 1 {
		slotsPerDay = 1
	}

	todayStart := time.Date(nowCST.Year(), nowCST.Month(), nowCST.Day(), 0, 0, 0, 0, utils.ChinaLoc)
	createdCST := utils.ToCST(createdAt)
	createdStart := time.Date(createdCST.Year(), createdCST.Month(), createdCST.Day(), 0, 0, 0, 0, utils.ChinaLoc)

	daysSinceCreated := int(todayStart.Sub(createdStart).Hours() / 24)
	if daysSinceCreated < 0 {
		daysSinceCreated = 0
	}
	activeDays := daysSinceCreated + 1
	if activeDays > days {
		activeDays = days
	}
	if activeDays < 1 {
		activeDays = 1
	}

	expectedCount = slotsPerDay * activeDays
	if expectedCount > 0 {
		rate = float64(takenCount) / float64(expectedCount) * 100
		if rate < 0 {
			rate = 0
		}
		if rate > 100 {
			rate = 100
		}
		rate = math.Round(rate*10) / 10
	}
	return expectedCount, rate
}

// ListMedications returns medications for the active profile along with today's CST check-in slots.
func ListMedications(c *gin.Context) {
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

	rows, err := db.Pool.Query(ctx,
		`SELECT id, profile_id, name, COALESCE(brand_name, ''), COALESCE(dosage, ''), COALESCE(frequency, ''),
		        COALESCE(reminder_time, ''), COALESCE(schedule_times, ''), is_active, created_at
		 FROM medications
		 WHERE profile_id = $1
		 ORDER BY is_active DESC, created_at DESC`, profile.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to query medications"})
		return
	}
	defer rows.Close()

	meds := make([]MedicationItemResponse, 0)
	medIDs := make([]int, 0)
	for rows.Next() {
		var m MedicationItemResponse
		var schedJSON string
		if err := rows.Scan(&m.ID, &m.ProfileID, &m.Name, &m.BrandName, &m.Dosage, &m.Frequency,
			&m.ReminderTime, &schedJSON, &m.IsActive, &m.CreatedAt); err != nil {
			continue
		}
		m.ScheduleTimes = parseScheduleTimes(schedJSON, m.ReminderTime)
		if m.ReminderTime == "" && len(m.ScheduleTimes) > 0 {
			m.ReminderTime = m.ScheduleTimes[0]
		}
		m.CreatedAt = utils.ToCST(m.CreatedAt)
		meds = append(meds, m)
		medIDs = append(medIDs, m.ID)
	}

	nowCST := utils.NowCST()
	today := utils.TodayCST()
	todayStart := time.Date(nowCST.Year(), nowCST.Month(), nowCST.Day(), 0, 0, 0, 0, utils.ChinaLoc)
	tomorrowStart := todayStart.AddDate(0, 0, 1)

	type logEntry struct {
		ID          int
		MedID       int
		PlannedSlot string
		Skipped     bool
		TakenAt     time.Time
	}
	logsByMed := make(map[int][]logEntry)

	if len(medIDs) > 0 {
		logRows, err := db.Pool.Query(ctx, `
			SELECT id, medication_id, COALESCE(planned_slot, ''), COALESCE(skipped, false), taken_at
			FROM medication_logs
			WHERE medication_id = ANY($1)
			  AND (
			    planned_date = $2
			    OR (COALESCE(planned_date, '') = '' AND taken_at >= $3 AND taken_at < $4)
			  )
			ORDER BY taken_at ASC, id ASC
		`, medIDs, today, todayStart.UTC(), tomorrowStart.UTC())
		if err == nil {
			defer logRows.Close()
			for logRows.Next() {
				var l logEntry
				if err := logRows.Scan(&l.ID, &l.MedID, &l.PlannedSlot, &l.Skipped, &l.TakenAt); err != nil {
					continue
				}
				logsByMed[l.MedID] = append(logsByMed[l.MedID], l)
			}
		}
	}

	for i := range meds {
		m := &meds[i]
		entries := logsByMed[m.ID]
		slots := make([]TodayMedSlot, len(m.ScheduleTimes))
		usedEntry := make([]bool, len(entries))

		// First pass: exact planned_slot matches
		for si, slot := range m.ScheduleTimes {
			slots[si] = TodayMedSlot{
				Slot:   slot,
				Status: "pending",
			}
			for ei, e := range entries {
				if e.PlannedSlot != slot {
					continue
				}
				usedEntry[ei] = true
				idCopy := e.ID
				act := utils.ToCST(e.TakenAt).Format("15:04")
				if !e.Skipped {
					slots[si].Status = "taken"
					slots[si].LogID = &idCopy
					slots[si].ActionAt = &act
					break
				} else if slots[si].Status == "pending" {
					slots[si].Status = "skipped"
					slots[si].LogID = &idCopy
					slots[si].ActionAt = &act
				}
			}
		}

		// Second pass: legacy logs without planned_slot attach to first remaining pending slot
		for ei, e := range entries {
			if usedEntry[ei] || e.PlannedSlot != "" {
				continue
			}
			for si := range slots {
				if slots[si].Status == "pending" {
					idCopy := e.ID
					act := utils.ToCST(e.TakenAt).Format("15:04")
					if e.Skipped {
						slots[si].Status = "skipped"
					} else {
						slots[si].Status = "taken"
					}
					slots[si].LogID = &idCopy
					slots[si].ActionAt = &act
					break
				}
			}
		}

		m.TodaySlots = slots
	}

	c.JSON(http.StatusOK, gin.H{
		"data":       meds,
		"profile_id": profile.ID,
		"today":      today,
	})
}

// CreateMedication adds a new medication to the profile.
func CreateMedication(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req MedicationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填写药物名称"})
		return
	}

	ctx := context.Background()
	profile, err := ResolveProfileAccess(ctx, openid, req.requestedProfileID(c), true)
	if err != nil {
		writeProfileAccessError(c, err)
		return
	}

	slots, primaryTime, scheduleJSON := req.effectiveScheduleTimes()
	brandName := req.effectiveBrandName()
	ownerOpenID := profile.OwnerOpenID
	if ownerOpenID == "" {
		ownerOpenID = openid
	}

	var id int
	err = db.Pool.QueryRow(ctx,
		`INSERT INTO medications (user_id, profile_id, name, brand_name, dosage, frequency, reminder_time, schedule_times)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		ownerOpenID, profile.ID, strings.TrimSpace(req.Name), brandName,
		strings.TrimSpace(req.Dosage), strings.TrimSpace(req.Frequency), primaryTime, scheduleJSON).Scan(&id)
	if err != nil {
		log.Error("failed to create medication", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create medication"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"id":             id,
		"profile_id":     profile.ID,
		"schedule_times": slots,
		"message":        "药物添加成功",
	})
}

// UpdateMedication updates an existing medication.
func UpdateMedication(c *gin.Context) {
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

	var req MedicationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}

	ctx := context.Background()
	var medOwner string
	var medProfileID *int
	err = db.Pool.QueryRow(ctx,
		`SELECT user_id, profile_id FROM medications WHERE id = $1`, id).
		Scan(&medOwner, &medProfileID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Medication not found"})
		return
	}

	if medProfileID != nil && *medProfileID > 0 {
		if _, err := ResolveProfileAccess(ctx, openid, *medProfileID, true); err != nil {
			writeProfileAccessError(c, err)
			return
		}
	} else if medOwner != openid {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权修改该药物"})
		return
	}

	slots, primaryTime, scheduleJSON := req.effectiveScheduleTimes()
	brandName := req.effectiveBrandName()

	result, err := db.Pool.Exec(ctx,
		`UPDATE medications
		 SET name = $1, brand_name = $2, dosage = $3, frequency = $4,
		     reminder_time = $5, schedule_times = $6, updated_at = NOW()
		 WHERE id = $7`,
		strings.TrimSpace(req.Name), brandName, strings.TrimSpace(req.Dosage),
		strings.TrimSpace(req.Frequency), primaryTime, scheduleJSON, id)
	if err != nil || result.RowsAffected() == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Medication not found"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message":        "更新成功",
		"schedule_times": slots,
	})
}

// DeleteMedication deactivates a medication.
func DeleteMedication(c *gin.Context) {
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
	var medOwner string
	var medProfileID *int
	err = db.Pool.QueryRow(ctx,
		`SELECT user_id, profile_id FROM medications WHERE id = $1`, id).
		Scan(&medOwner, &medProfileID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Medication not found"})
		return
	}

	if medProfileID != nil && *medProfileID > 0 {
		if _, err := ResolveProfileAccess(ctx, openid, *medProfileID, true); err != nil {
			writeProfileAccessError(c, err)
			return
		}
	} else if medOwner != openid {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权停用该药物"})
		return
	}

	result, err := db.Pool.Exec(ctx,
		`UPDATE medications SET is_active = FALSE, updated_at = NOW() WHERE id = $1`, id)
	if err != nil || result.RowsAffected() == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Medication not found"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "已停用"})
}

// LogMedication records a medication intake or skip with duplicate-dose protection.
func LogMedication(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req MedicationLogRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}

	ctx := context.Background()
	var medUser string
	var medProfileID *int
	err := db.Pool.QueryRow(ctx,
		`SELECT user_id, profile_id FROM medications WHERE id = $1`, req.MedicationID).
		Scan(&medUser, &medProfileID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "药物不存在"})
		return
	}

	var profile *HealthProfile
	if medProfileID != nil && *medProfileID > 0 {
		profile, err = ResolveProfileAccess(ctx, openid, *medProfileID, true)
		if err != nil {
			writeProfileAccessError(c, err)
			return
		}
	} else if medUser != openid {
		c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized"})
		return
	} else {
		profile, _ = ResolveProfileAccess(ctx, openid, 0, true)
	}

	plannedDate := strings.TrimSpace(req.PlannedDate)
	if plannedDate == "" {
		plannedDate = strings.TrimSpace(req.PlannedDateAlt)
	}
	if plannedDate == "" {
		plannedDate = utils.TodayCST()
	}

	plannedSlot := strings.TrimSpace(req.PlannedSlot)
	if plannedSlot == "" {
		plannedSlot = strings.TrimSpace(req.PlannedSlotAlt)
	}

	// Duplicate-dose protection for slotted check-ins
	if plannedSlot != "" {
		var existingID int
		var existingSkipped bool
		err := db.Pool.QueryRow(ctx, `
			SELECT id, COALESCE(skipped, false)
			FROM medication_logs
			WHERE medication_id = $1 AND planned_date = $2 AND planned_slot = $3
			LIMIT 1
		`, req.MedicationID, plannedDate, plannedSlot).Scan(&existingID, &existingSkipped)
		if err == nil {
			if !existingSkipped {
				c.JSON(http.StatusConflict, gin.H{
					"error":         "该时段已服药打卡，请勿重复服药",
					"already_taken": true,
					"log_id":        existingID,
				})
				return
			}
			if !req.Skipped {
				// Upgrade previously skipped slot to taken
				_, upErr := db.Pool.Exec(ctx, `
					UPDATE medication_logs
					SET skipped = false, note = $1, taken_at = $2
					WHERE id = $3
				`, req.Note, time.Now().UTC(), existingID)
				if upErr != nil {
					log.Error("failed to update skipped med log", "error", upErr)
					c.JSON(http.StatusInternalServerError, gin.H{"error": "打卡失败"})
					return
				}
				c.JSON(http.StatusOK, gin.H{"id": existingID, "message": "服药打卡成功"})
				return
			}
			c.JSON(http.StatusOK, gin.H{"id": existingID, "message": "已记录跳过"})
			return
		}
	}

	ownerOpenID := medUser
	var profileIDArg *int
	if profile != nil {
		if profile.OwnerOpenID != "" {
			ownerOpenID = profile.OwnerOpenID
		}
		pid := profile.ID
		profileIDArg = &pid
	}

	var id int
	err = db.Pool.QueryRow(ctx,
		`INSERT INTO medication_logs (medication_id, user_id, profile_id, skipped, note, planned_date, planned_slot, taken_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		req.MedicationID, ownerOpenID, profileIDArg, req.Skipped, req.Note, plannedDate, plannedSlot, time.Now().UTC()).Scan(&id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			c.JSON(http.StatusConflict, gin.H{
				"error":         "该时段已服药打卡，请勿重复服药",
				"already_taken": true,
			})
			return
		}
		log.Error("failed to log medication", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to log"})
		return
	}

	action := "服药打卡成功"
	if req.Skipped {
		action = "已记录跳过"
	}
	c.JSON(http.StatusOK, gin.H{"id": id, "message": action})
}

// UndoMedicationLog removes a same-day check-in log in case of accidental tap.
func UndoMedicationLog(c *gin.Context) {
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
	var logOwner, plannedDate string
	var profileID *int
	var takenAt time.Time
	err = db.Pool.QueryRow(ctx, `
		SELECT ml.user_id, COALESCE(ml.profile_id, m.profile_id), COALESCE(ml.planned_date, ''), ml.taken_at
		FROM medication_logs ml
		LEFT JOIN medications m ON m.id = ml.medication_id
		WHERE ml.id = $1
	`, id).Scan(&logOwner, &profileID, &plannedDate, &takenAt)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "打卡记录不存在"})
		return
	}

	if profileID != nil && *profileID > 0 {
		if _, err := ResolveProfileAccess(ctx, openid, *profileID, true); err != nil {
			writeProfileAccessError(c, err)
			return
		}
	} else if logOwner != openid {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权撤回该打卡记录"})
		return
	}

	today := utils.TodayCST()
	logDate := plannedDate
	if logDate == "" {
		logDate = utils.ToCST(takenAt).Format("2006-01-02")
	}
	if logDate != today {
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅支持撤回今日的服药打卡记录"})
		return
	}

	result, err := db.Pool.Exec(ctx, `DELETE FROM medication_logs WHERE id = $1`, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "撤回失败"})
		return
	}
	if result.RowsAffected() == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "打卡记录不存在"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "已撤回本次打卡"})
}

// GetMedicationAdherence returns true adherence statistics based on expected scheduled doses.
func GetMedicationAdherence(c *gin.Context) {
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

	days := 30
	if d := c.Query("days"); d != "" {
		if v, err := strconv.Atoi(d); err == nil && v > 0 {
			days = v
		}
	}
	if days > 365 {
		days = 365
	}

	results, err := queryProfileMedicationAdherence(ctx, profile.ID, "", days)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to query adherence"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"data":        results,
		"period_days": days,
		"profile_id":  profile.ID,
	})
}

func queryProfileMedicationAdherence(ctx context.Context, profileID int, legacyUserID string, days int) ([]MedicationAdherenceItem, error) {
	nowCST := utils.NowCST()
	todayStart := time.Date(nowCST.Year(), nowCST.Month(), nowCST.Day(), 0, 0, 0, 0, utils.ChinaLoc)
	since := todayStart.AddDate(0, 0, -(days - 1)).UTC()

	var query string
	var arg interface{}
	if profileID > 0 {
		query = `
			SELECT m.id, m.name, COALESCE(m.brand_name, ''), COALESCE(m.dosage, ''), COALESCE(m.frequency, ''),
			       COALESCE(m.reminder_time, ''), COALESCE(m.schedule_times, ''), m.created_at,
			       COUNT(ml.id) FILTER (WHERE NOT COALESCE(ml.skipped, false)) AS taken_count,
			       COUNT(ml.id) FILTER (WHERE COALESCE(ml.skipped, false)) AS skipped_count,
			       COUNT(ml.id) AS total_logs
			FROM medications m
			LEFT JOIN medication_logs ml ON ml.medication_id = m.id AND ml.taken_at >= $2
			WHERE m.profile_id = $1 AND m.is_active = TRUE
			GROUP BY m.id, m.name, m.brand_name, m.dosage, m.frequency, m.reminder_time, m.schedule_times, m.created_at
			ORDER BY m.created_at DESC`
		arg = profileID
	} else {
		query = `
			SELECT m.id, m.name, COALESCE(m.brand_name, ''), COALESCE(m.dosage, ''), COALESCE(m.frequency, ''),
			       COALESCE(m.reminder_time, ''), COALESCE(m.schedule_times, ''), m.created_at,
			       COUNT(ml.id) FILTER (WHERE NOT COALESCE(ml.skipped, false)) AS taken_count,
			       COUNT(ml.id) FILTER (WHERE COALESCE(ml.skipped, false)) AS skipped_count,
			       COUNT(ml.id) AS total_logs
			FROM medications m
			LEFT JOIN medication_logs ml ON ml.medication_id = m.id AND ml.taken_at >= $2
			WHERE m.user_id = $1 AND m.is_active = TRUE
			GROUP BY m.id, m.name, m.brand_name, m.dosage, m.frequency, m.reminder_time, m.schedule_times, m.created_at
			ORDER BY m.created_at DESC`
		arg = legacyUserID
	}

	rows, err := db.Pool.Query(ctx, query, arg, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := make([]MedicationAdherenceItem, 0)
	for rows.Next() {
		var item MedicationAdherenceItem
		var reminderTime, scheduleJSON string
		var createdAt time.Time
		if err := rows.Scan(
			&item.MedicationID, &item.Name, &item.BrandName, &item.Dosage, &item.Frequency,
			&reminderTime, &scheduleJSON, &createdAt,
			&item.TakenCount, &item.SkippedCount, &item.TotalLogs,
		); err != nil {
			continue
		}
		slots := parseScheduleTimes(scheduleJSON, reminderTime)
		item.ExpectedCount, item.Rate = computeMedicationAdherenceMetrics(slots, createdAt, nowCST, days, item.TakenCount)
		results = append(results, item)
	}
	return results, nil
}
