package handlers

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"bbflow-server/db"
	"bbflow-server/logging"
	"bbflow-server/utils"

	"github.com/gin-gonic/gin"
)

type Insight struct {
	Type    string `json:"type"`
	Level   string `json:"level"`
	Title   string `json:"title"`
	Message string `json:"message"`
}

type InsightsResponse struct {
	Period           string    `json:"period"`
	ProfileID        int       `json:"profile_id"`
	RecordCount      int       `json:"record_count"`
	AvgSystolic      float64   `json:"avg_systolic"`
	AvgDiastolic     float64   `json:"avg_diastolic"`
	AvgHeartRate     float64   `json:"avg_heart_rate"`
	AvgPulsePressure float64   `json:"avg_pulse_pressure"`
	MaxSystolic      int       `json:"max_systolic"`
	MinSystolic      int       `json:"min_systolic"`
	MaxDiastolic     int       `json:"max_diastolic"`
	MinDiastolic     int       `json:"min_diastolic"`
	MorningAvgSys    float64   `json:"morning_avg_sys"`
	MorningAvgDia    float64   `json:"morning_avg_dia"`
	EveningAvgSys    float64   `json:"evening_avg_sys"`
	EveningAvgDia    float64   `json:"evening_avg_dia"`
	TargetRate       float64   `json:"target_rate"`
	HypotensionCount int       `json:"hypotension_count"`
	CriticalCount    int       `json:"critical_count"`
	TargetSysHigh    int       `json:"target_sys_high"`
	TargetDiaHigh    int       `json:"target_dia_high"`
	TargetSysLow     int       `json:"target_sys_low"`
	TargetDiaLow     int       `json:"target_dia_low"`
	Insights         []Insight `json:"insights"`
}

type bpMeasurement struct {
	Systolic   int
	Diastolic  int
	HeartRate  *int
	MeasuredAt time.Time
}

// GetHealthInsights returns personalized, clinically vetted health insights for the profile.
func GetHealthInsights(c *gin.Context) {
	log := logging.FromGin(c)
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
		if v, err := strconv.Atoi(d); err == nil && v > 0 && v <= 365 {
			days = v
		}
	}

	since := utils.NowCST().AddDate(0, 0, -days)

	rows, err := db.Pool.Query(ctx,
		`SELECT systolic, diastolic, heart_rate, measured_at
		 FROM bp_records WHERE profile_id = $1 AND measured_at >= $2
		 ORDER BY measured_at ASC`, profile.ID, since)
	if err != nil {
		log.Error("failed to query records for insights", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate insights"})
		return
	}
	defer rows.Close()

	records := make([]bpMeasurement, 0)
	for rows.Next() {
		var m bpMeasurement
		if err := rows.Scan(&m.Systolic, &m.Diastolic, &m.HeartRate, &m.MeasuredAt); err != nil {
			continue
		}
		records = append(records, m)
	}

	resp := computeHealthInsights(records, days, profile)

	_, _ = db.Pool.Exec(ctx,
		`INSERT INTO analytics_events (user_id, event_type, event_data) VALUES ($1, 'view_insights', $2)`,
		openid, fmt.Sprintf(`{"days": %d, "profile_id": %d}`, days, profile.ID))

	log.Info("health insights generated", "openid", openid, "profile_id", profile.ID, "records", len(records), "insights", len(resp.Insights))
	c.JSON(http.StatusOK, resp)
}

func computeHealthInsights(records []bpMeasurement, days int, profile *HealthProfile) InsightsResponse {
	tSysHigh, tDiaHigh, tSysLow, tDiaLow := resolveTargets(profile)
	profileID := 0
	if profile != nil {
		profileID = profile.ID
	}

	if len(records) == 0 {
		return InsightsResponse{
			Period:        formatPeriod(days),
			ProfileID:     profileID,
			RecordCount:   0,
			TargetSysHigh: tSysHigh,
			TargetDiaHigh: tDiaHigh,
			TargetSysLow:  tSysLow,
			TargetDiaLow:  tDiaLow,
			Insights: []Insight{{
				Type:    "info",
				Level:   "info",
				Title:   "数据不足",
				Message: "该时段暂无血压记录，建议早晚规律测量并记录，以便为您生成个性化健康洞察。",
			}},
		}
	}

	var sumSys, sumDia, sumHR float64
	var hrCount int
	maxSys, minSys := 0, 999
	maxDia, minDia := 0, 999
	var morningSys, morningDia, eveningSys, eveningDia float64
	var morningCount, eveningCount int
	inTargetCount := 0
	hypotensionCount := 0
	criticalCount := 0
	consecutiveHigh := 0
	maxConsecutiveHigh := 0

	for _, r := range records {
		sumSys += float64(r.Systolic)
		sumDia += float64(r.Diastolic)
		if r.HeartRate != nil && *r.HeartRate > 0 {
			sumHR += float64(*r.HeartRate)
			hrCount++
		}
		if r.Systolic > maxSys {
			maxSys = r.Systolic
		}
		if r.Systolic < minSys {
			minSys = r.Systolic
		}
		if r.Diastolic > maxDia {
			maxDia = r.Diastolic
		}
		if r.Diastolic < minDia {
			minDia = r.Diastolic
		}

		// ALWAYS evaluate time periods in CST (Asia/Shanghai)
		h := utils.ToCST(r.MeasuredAt).Hour()
		if h >= 5 && h < 11 {
			morningSys += float64(r.Systolic)
			morningDia += float64(r.Diastolic)
			morningCount++
		} else if h >= 18 && h < 24 {
			eveningSys += float64(r.Systolic)
			eveningDia += float64(r.Diastolic)
			eveningCount++
		}

		if r.Systolic >= 180 || r.Diastolic >= 110 {
			criticalCount++
		}
		if r.Systolic < tSysLow || r.Diastolic < tDiaLow {
			hypotensionCount++
		}
		if r.Systolic >= tSysLow && r.Systolic < tSysHigh && r.Diastolic >= tDiaLow && r.Diastolic < tDiaHigh {
			inTargetCount++
		}

		if r.Systolic >= tSysHigh || r.Diastolic >= tDiaHigh {
			consecutiveHigh++
			if consecutiveHigh > maxConsecutiveHigh {
				maxConsecutiveHigh = consecutiveHigh
			}
		} else {
			consecutiveHigh = 0
		}
	}

	n := float64(len(records))
	avgSys := sumSys / n
	avgDia := sumDia / n
	avgPulsePressure := avgSys - avgDia
	avgHR := 0.0
	if hrCount > 0 {
		avgHR = sumHR / float64(hrCount)
	}
	targetRate := float64(inTargetCount) / n * 100

	morningAvgSys, morningAvgDia := 0.0, 0.0
	if morningCount > 0 {
		morningAvgSys = morningSys / float64(morningCount)
		morningAvgDia = morningDia / float64(morningCount)
	}
	eveningAvgSys, eveningAvgDia := 0.0, 0.0
	if eveningCount > 0 {
		eveningAvgSys = eveningSys / float64(eveningCount)
		eveningAvgDia = eveningDia / float64(eveningCount)
	}

	insights := make([]Insight, 0, 8)
	avgIsHypo := avgSys < float64(tSysLow) || avgDia < float64(tDiaLow)
	avgIsCritical := avgSys >= 180 || avgDia >= 110

	// 1. Hypotension check FIRST (never praise low BP as "controlled well")
	if avgIsHypo {
		insights = append(insights, Insight{
			Type:    "hypotension",
			Level:   "critical",
			Title:   "平均血压偏低提示",
			Message: fmt.Sprintf("该时段平均血压为 %.0f/%.0f mmHg，低于安全下限（%d/%d mmHg）。低血压易诱发头晕、黑朦和跌倒风险，请起身放慢动作，切勿自行加药，并尽快咨询医生评估降压方案。", avgSys, avgDia, tSysLow, tDiaLow),
		})
	} else if hypotensionCount > 0 {
		insights = append(insights, Insight{
			Type:    "hypotension",
			Level:   "warning",
			Title:   "低血压提示",
			Message: fmt.Sprintf("检测到 %d 次低于安全下限（<%d/%d mmHg）的低血压读数。若伴随头晕乏力请及时坐卧休息，复诊时请告知医生排查是否降压过度。", hypotensionCount, tSysLow, tDiaLow),
		})
	}

	// 2. Critical high check
	if avgIsCritical {
		insights = append(insights, Insight{
			Type:    "risk",
			Level:   "critical",
			Title:   "平均血压达三级高血压/危急水平",
			Message: fmt.Sprintf("该时段平均血压高达 %.0f/%.0f mmHg，存在较高心脑血管风险，请尽快就医并遵医嘱规范调整治疗方案。", avgSys, avgDia),
		})
	} else if criticalCount > 0 {
		insights = append(insights, Insight{
			Type:    "risk",
			Level:   "critical",
			Title:   "存在危急高血压读数",
			Message: fmt.Sprintf("检测到 %d 次达到或超过 180/110 mmHg 的危急高值。若测量时安静坐姿仍偏高，请尽快联系医生评估。", criticalCount),
		})
	}

	// 3. Personalized target & isolated diastolic hypertension check
	if !avgIsCritical {
		sysAbove := avgSys >= float64(tSysHigh)
		diaAbove := avgDia >= float64(tDiaHigh)

		if sysAbove && diaAbove {
			insights = append(insights, Insight{
				Type:    "risk",
				Level:   "warning",
				Title:   "平均血压高于个人目标",
				Message: fmt.Sprintf("您的平均血压为 %.0f/%.0f mmHg，高于当前控压目标（<%d/%d mmHg），达标率 %.0f%%。建议规律服药、清淡低盐饮食并复诊评估。", avgSys, avgDia, tSysHigh, tDiaHigh, targetRate),
			})
		} else if !sysAbove && diaAbove {
			insights = append(insights, Insight{
				Type:    "risk",
				Level:   "warning",
				Title:   "单纯舒张压（低压）偏高",
				Message: fmt.Sprintf("您的平均高压正常（%.0f mmHg），但平均低压偏高（%.0f mmHg，目标 <%d mmHg）。中青年单纯低压偏高多与熬夜睡眠不足、工作精神压力、高盐饮食及体重偏重相关，建议优先保证睡眠、减盐控重与规律运动，并持续监测。", avgSys, avgDia, tDiaHigh),
			})
		} else if sysAbove && !diaAbove {
			insights = append(insights, Insight{
				Type:    "risk",
				Level:   "warning",
				Title:   "收缩压（高压）偏高",
				Message: fmt.Sprintf("您的平均高压为 %.0f mmHg，高于个人目标（<%d mmHg），平均低压为 %.0f mmHg。建议规律早晚测压、减少钠盐摄入，并结合用药情况咨询医生。", avgSys, tSysHigh, avgDia),
			})
		} else if !avgIsHypo && hypotensionCount == 0 && criticalCount == 0 {
			insights = append(insights, Insight{
				Type:    "positive",
				Level:   "good",
				Title:   "血压控制良好",
				Message: fmt.Sprintf("您的平均血压 %.0f/%.0f mmHg 稳定在个人控压目标（<%d/%d mmHg）内，达标率 %.0f%%，请继续保持！", avgSys, avgDia, tSysHigh, tDiaHigh, targetRate),
			})
		}
	}

	// 4. Resting heart rate insight (middle-aged stress / sympathetic activation)
	if hrCount >= 3 && avgHR >= 80 {
		insights = append(insights, Insight{
			Type:    "tip",
			Level:   "warning",
			Title:   "静息心率偏快",
			Message: fmt.Sprintf("近阶段平均静息心率为 %.0f 次/分（≥80 次/分）。心率偏快常与交感神经兴奋、熬夜疲劳、工作压力或浓茶咖啡有关，建议规律有氧运动、改善作息，复诊时可向医生反映。", avgHR),
		})
	}

	// 5. Elderly wide pulse pressure insight (> 60 mmHg)
	if len(records) >= 3 && avgPulsePressure > 60 {
		insights = append(insights, Insight{
			Type:    "risk",
			Level:   "warning",
			Title:   "脉压差偏大",
			Message: fmt.Sprintf("您的平均脉压差约为 %.0f mmHg（>60 mmHg）。中老年群体脉压差偏大常与动脉硬化、血管弹性下降有关，降压过程中需注意避免舒张压过低（建议保持 ≥%d mmHg），复诊时请与医生沟通。", avgPulsePressure, tDiaLow),
		})
	}

	// 6. Consecutive high readings
	if maxConsecutiveHigh >= 3 {
		insights = append(insights, Insight{
			Type:    "risk",
			Level:   "warning",
			Title:   "连续血压偏高",
			Message: fmt.Sprintf("检测到连续 %d 次血压高于个人目标（%d/%d mmHg）。持续偏高值得关注，建议核对近期服药情况并尽快咨询医生。", maxConsecutiveHigh, tSysHigh, tDiaHigh),
		})
	}

	// 7. Large systolic variability
	sysRange := maxSys - minSys
	if sysRange > 40 && len(records) >= 5 {
		insights = append(insights, Insight{
			Type:    "info",
			Level:   "info",
			Title:   "血压波动较大",
			Message: fmt.Sprintf("收缩压最高与最低差值达 %d mmHg（%d～%d mmHg）。波动较大建议在固定时段、静坐5分钟后规范测量，并向医生反馈用药平稳性。", sysRange, minSys, maxSys),
		})
	}

	// 8. Morning surge (CST morning 5-10 vs evening 18-23)
	if morningCount >= 3 && eveningCount >= 3 {
		diff := morningAvgSys - eveningAvgSys
		if diff > 15 {
			insights = append(insights, Insight{
				Type:    "risk",
				Level:   "warning",
				Title:   "晨间血压偏高（晨峰现象）",
				Message: fmt.Sprintf("清晨平均血压（%.0f/%.0f）比晚间（%.0f/%.0f）高压高出 %.0f mmHg。晨间血压骤升需要重点关注，建议醒后排尿静坐测量，并咨询医生评估长效控压方案。", morningAvgSys, morningAvgDia, eveningAvgSys, eveningAvgDia, diff),
			})
		}
	}

	// 9. Measurement frequency
	if days >= 7 && len(records) < days/3 {
		insights = append(insights, Insight{
			Type:    "tip",
			Level:   "info",
			Title:   "建议增加测量频率",
			Message: fmt.Sprintf("过去 %d 天仅有 %d 条记录。建议每周至少连续几天在早晚固定时段各测一次，以便更准确评估血压趋势。", days, len(records)),
		})
	}

	// 10. Trend analysis (check BOTH systolic and diastolic)
	if len(records) >= 6 {
		mid := len(records) / 2
		var firstSys, firstDia, secondSys, secondDia float64
		for _, r := range records[:mid] {
			firstSys += float64(r.Systolic)
			firstDia += float64(r.Diastolic)
		}
		firstSys /= float64(mid)
		firstDia /= float64(mid)

		secondN := float64(len(records) - mid)
		for _, r := range records[mid:] {
			secondSys += float64(r.Systolic)
			secondDia += float64(r.Diastolic)
		}
		secondSys /= secondN
		secondDia /= secondN

		sysDiff := secondSys - firstSys
		diaDiff := secondDia - firstDia

		if sysDiff > 10 || diaDiff > 6 {
			detail := buildTrendDiffText(sysDiff, diaDiff, true)
			insights = append(insights, Insight{
				Type:    "risk",
				Level:   "warning",
				Title:   "血压呈上升趋势",
				Message: fmt.Sprintf("与前期相比，近期%s，建议留意作息、饮食、情绪及服药规律，必要时咨询医生。", detail),
			})
		} else if sysDiff < -10 || diaDiff < -6 {
			detail := buildTrendDiffText(-sysDiff, -diaDiff, false)
			if !avgIsHypo && hypotensionCount == 0 {
				insights = append(insights, Insight{
					Type:    "positive",
					Level:   "good",
					Title:   "血压呈下降趋势",
					Message: fmt.Sprintf("与前期相比，近期%s，整体趋势向好，请继续坚持规律监测。", detail),
				})
			} else {
				insights = append(insights, Insight{
					Type:    "info",
					Level:   "info",
					Title:   "近期血压明显回落",
					Message: fmt.Sprintf("与前期相比，近期%s。因近期存在偏低读数，请注意监测避免血压过低。", detail),
				})
			}
		}
	}

	// 11. Medical disclaimer
	insights = append(insights, Insight{
		Type:    "disclaimer",
		Level:   "info",
		Title:   "健康提示",
		Message: "以上分析仅基于您的历史记录自动生成，仅供日常健康管理参考，不构成医疗诊断或处方建议。如有不适请及时就医。",
	})

	return InsightsResponse{
		Period:           formatPeriod(days),
		ProfileID:        profileID,
		RecordCount:      len(records),
		AvgSystolic:      round1(avgSys),
		AvgDiastolic:     round1(avgDia),
		AvgHeartRate:     round1(avgHR),
		AvgPulsePressure: round1(avgPulsePressure),
		MaxSystolic:      maxSys,
		MinSystolic:      minSys,
		MaxDiastolic:     maxDia,
		MinDiastolic:     minDia,
		MorningAvgSys:    round1(morningAvgSys),
		MorningAvgDia:    round1(morningAvgDia),
		EveningAvgSys:    round1(eveningAvgSys),
		EveningAvgDia:    round1(eveningAvgDia),
		TargetRate:       round1(targetRate),
		HypotensionCount: hypotensionCount,
		CriticalCount:    criticalCount,
		TargetSysHigh:    tSysHigh,
		TargetDiaHigh:    tDiaHigh,
		TargetSysLow:     tSysLow,
		TargetDiaLow:     tDiaLow,
		Insights:         insights,
	}
}

func buildTrendDiffText(sysDelta, diaDelta float64, rising bool) string {
	verb := "上升"
	if !rising {
		verb = "下降"
	}
	sysMoved := sysDelta > 10
	diaMoved := diaDelta > 6
	switch {
	case sysMoved && diaMoved:
		return fmt.Sprintf("收缩压平均%s约 %.0f mmHg、舒张压平均%s约 %.0f mmHg", verb, sysDelta, verb, diaDelta)
	case sysMoved:
		return fmt.Sprintf("收缩压平均%s约 %.0f mmHg", verb, sysDelta)
	default:
		return fmt.Sprintf("舒张压平均%s约 %.0f mmHg", verb, diaDelta)
	}
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func formatPeriod(days int) string {
	if days <= 7 {
		return "近一周"
	} else if days <= 30 {
		return "近一个月"
	} else if days <= 90 {
		return "近三个月"
	}
	return "近" + strconv.Itoa(days) + "天"
}
