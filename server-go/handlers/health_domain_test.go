package handlers

import (
	"strings"
	"testing"
	"time"

	"bbflow-server/utils"
)

func intPtr(v int) *int { return &v }

func TestEvaluateBPRecord_ClinicalRules(t *testing.T) {
	defaultProfile := &HealthProfile{
		ID:            1,
		TargetSysHigh: 135,
		TargetDiaHigh: 85,
		TargetSysLow:  90,
		TargetDiaLow:  60,
	}
	elderProfile := &HealthProfile{
		ID:            2,
		TargetSysHigh: 150,
		TargetDiaHigh: 90,
		TargetSysLow:  90,
		TargetDiaLow:  60,
	}

	// Hypotension
	hypo := evaluateBPRecord(85, 55, defaultProfile)
	if !hypo.IsHypotension || hypo.Level != -2 || hypo.Color != "#722ed1" {
		t.Fatalf("expected hypotension level -2, got %+v", hypo)
	}

	// Critical high
	crit := evaluateBPRecord(185, 98, defaultProfile)
	if !crit.IsCritical || crit.Level != 3 || !crit.HighPulsePressure {
		t.Fatalf("expected critical level 3 with high pulse pressure, got %+v", crit)
	}

	// Personalized elder target (145/85 is WITHIN 150/90!)
	elderOK := evaluateBPRecord(145, 85, elderProfile)
	if elderOK.Level != 0 {
		t.Fatalf("expected elder 145/85 within 150/90 target (level 0), got %+v", elderOK)
	}

	// Default target (145/85 EXCEEDS 135/85 -> level 1)
	stdHigh := evaluateBPRecord(145, 85, defaultProfile)
	if stdHigh.Level != 1 {
		t.Fatalf("expected standard 145/85 above 135/85 target (level 1), got %+v", stdHigh)
	}

	// Isolated diastolic
	isoDia := evaluateBPRecord(125, 90, defaultProfile)
	if isoDia.Level != 1 || !strings.Contains(isoDia.Advice, "舒张压") {
		t.Fatalf("expected isolated diastolic warning, got %+v", isoDia)
	}
}

func TestComputeHealthInsights_HypotensionNeverPraised(t *testing.T) {
	profile := &HealthProfile{
		ID:            1,
		TargetSysHigh: 135,
		TargetDiaHigh: 85,
		TargetSysLow:  90,
		TargetDiaLow:  60,
	}
	t1 := time.Date(2026, 11, 20, 0, 30, 0, 0, time.UTC) // 08:30 CST
	records := []bpMeasurement{
		{Systolic: 86, Diastolic: 54, HeartRate: intPtr(68), MeasuredAt: t1},
		{Systolic: 92, Diastolic: 58, HeartRate: nil, MeasuredAt: t1.Add(24 * time.Hour)},
		{Systolic: 105, Diastolic: 64, HeartRate: intPtr(72), MeasuredAt: t1.Add(48 * time.Hour)},
	}

	resp := computeHealthInsights(records, 30, profile)
	if resp.HypotensionCount != 2 {
		t.Fatalf("expected 2 hypotension records, got %d", resp.HypotensionCount)
	}
	// AvgHR must ONLY average 68 and 72 -> 70.0 (NOT dilute with nil!)
	if resp.AvgHeartRate != 70.0 {
		t.Fatalf("expected AvgHeartRate 70.0 ignoring nil, got %.1f", resp.AvgHeartRate)
	}
	// CST 08:30 -> morning count must be 3
	if resp.MorningAvgSys == 0 || resp.MorningAvgDia == 0 {
		t.Fatalf("expected CST morning avg to be populated, got %.1f/%.1f", resp.MorningAvgSys, resp.MorningAvgDia)
	}
	hasHypo := false
	for _, ins := range resp.Insights {
		if ins.Type == "hypotension" {
			hasHypo = true
		}
		if ins.Title == "血压控制良好" {
			t.Fatalf("hypotension must NEVER be praised as 血压控制良好: %+v", resp.Insights)
		}
	}
	if !hasHypo {
		t.Fatalf("expected hypotension insight, got %+v", resp.Insights)
	}
}

func TestComputeHealthInsights_IsolatedDiastolicFastHRAndCSTPeriods(t *testing.T) {
	profile := &HealthProfile{
		ID:            2,
		TargetSysHigh: 135,
		TargetDiaHigh: 85,
		TargetSysLow:  90,
		TargetDiaLow:  60,
	}
	// 00:00 UTC = 08:00 CST (morning), 12:00 UTC = 20:00 CST (evening)
	base := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	records := []bpMeasurement{
		{Systolic: 130, Diastolic: 84, HeartRate: intPtr(84), MeasuredAt: base},
		{Systolic: 112, Diastolic: 85, HeartRate: intPtr(86), MeasuredAt: base.Add(12 * time.Hour)},
		{Systolic: 132, Diastolic: 88, HeartRate: intPtr(88), MeasuredAt: base.Add(24 * time.Hour)},
		{Systolic: 114, Diastolic: 90, HeartRate: intPtr(82), MeasuredAt: base.Add(36 * time.Hour)},
		{Systolic: 134, Diastolic: 94, HeartRate: intPtr(90), MeasuredAt: base.Add(48 * time.Hour)},
		{Systolic: 116, Diastolic: 96, HeartRate: intPtr(85), MeasuredAt: base.Add(60 * time.Hour)},
	}

	resp := computeHealthInsights(records, 30, profile)
	if resp.MorningAvgSys <= resp.EveningAvgSys+15 {
		t.Fatalf("expected CST morning surge (>15), got morning=%.1f evening=%.1f", resp.MorningAvgSys, resp.EveningAvgSys)
	}

	titles := make(map[string]bool)
	for _, ins := range resp.Insights {
		titles[ins.Title] = true
	}
	for _, want := range []string{"单纯舒张压（低压）偏高", "静息心率偏快", "晨间血压偏高（晨峰现象）", "血压呈上升趋势"} {
		if !titles[want] {
			t.Errorf("expected insight %q, got titles=%v", want, titles)
		}
	}
}

func TestComputeHealthInsights_ElderlyPulsePressure(t *testing.T) {
	profile := &HealthProfile{
		ID:            3,
		TargetSysHigh: 150,
		TargetDiaHigh: 90,
		TargetSysLow:  90,
		TargetDiaLow:  60,
	}
	base := time.Date(2026, 11, 20, 1, 0, 0, 0, time.UTC)
	records := []bpMeasurement{
		{Systolic: 148, Diastolic: 72, MeasuredAt: base},
		{Systolic: 146, Diastolic: 70, MeasuredAt: base.Add(24 * time.Hour)},
		{Systolic: 149, Diastolic: 74, MeasuredAt: base.Add(48 * time.Hour)},
	}
	resp := computeHealthInsights(records, 30, profile)
	if resp.AvgPulsePressure <= 60 {
		t.Fatalf("expected AvgPulsePressure > 60, got %.1f", resp.AvgPulsePressure)
	}
	foundPP := false
	for _, ins := range resp.Insights {
		if ins.Title == "脉压差偏大" {
			foundPP = true
		}
	}
	if !foundPP {
		t.Fatalf("expected 脉压差偏大 insight, got %+v", resp.Insights)
	}
}

func TestComputeMedicationAdherenceMetrics(t *testing.T) {
	nowCST := time.Date(2026, 11, 22, 16, 0, 0, 0, utils.ChinaLoc)
	created5DaysAgo := time.Date(2026, 11, 17, 9, 0, 0, 0, utils.ChinaLoc)

	// 2 slots/day * (5 + 1 = 6 active days) = 12 expected doses
	expected, rate := computeMedicationAdherenceMetrics([]string{"08:00", "20:00"}, created5DaysAgo, nowCST, 30, 9)
	if expected != 12 || rate != 75.0 {
		t.Fatalf("expected (12, 75.0), got (%d, %.1f)", expected, rate)
	}

	// Clamped at 100%
	expected2, rate2 := computeMedicationAdherenceMetrics([]string{"08:00"}, nowCST, nowCST, 30, 3)
	if expected2 != 1 || rate2 != 100.0 {
		t.Fatalf("expected (1, 100.0), got (%d, %.1f)", expected2, rate2)
	}
}

func TestRenderShareReportHTML_PureSVGNoCDNAndXSSSafe(t *testing.T) {
	tMorning := time.Date(2026, 11, 22, 0, 30, 0, 0, time.UTC) // 08:30 CST
	tEvening := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC) // 20:00 CST

	profile := ShareProfileInfo{
		ID:            1,
		DisplayName:   "爸爸",
		Relation:      "father",
		TargetSysHigh: 140,
		TargetDiaHigh: 90,
		TargetSysLow:  90,
		TargetDiaLow:  60,
	}
	records := []ShareRecord{
		{
			Systolic:       86,
			Diastolic:      56,
			HeartRate:      nil,
			MeasuredAt:     utils.ToCST(tEvening),
			MeasuredAtText: "2026-11-22 20:00",
			PeriodLabel:    "晚上",
			Tags:           []string{"服药后"},
			Note:           `<script>alert("xss")</script>`,
			Arm:            "left",
		},
		{
			Systolic:       136,
			Diastolic:      82,
			HeartRate:      intPtr(70),
			MeasuredAt:     utils.ToCST(tMorning),
			MeasuredAtText: "2026-11-22 08:30",
			PeriodLabel:    "清晨",
			Tags:           []string{"清晨空腹"},
			Note:           "状态平稳",
			Arm:            "right",
		},
	}

	bundle := &shareBundle{
		Profile: profile,
		Records: records,
		Summary: computeShareSummary(records, profile),
		Medications: []ShareMedication{
			{
				Name:          "氨氯地平",
				BrandName:     "络活喜",
				Dosage:        "5mg",
				Frequency:     "每日1次",
				ScheduleTimes: []string{"08:00"},
				TakenCount:    28,
				ExpectedCount: 30,
				AdherenceRate: 93.3,
			},
		},
		Meta: map[string]interface{}{"expiresAtText": "2026-11-29 16:00"},
	}

	out := renderShareReportHTML(bundle)
	if strings.Contains(out, "cdn.jsdelivr.net") || strings.Contains(out, "echarts") {
		t.Fatalf("H5 report must NOT depend on external CDN / ECharts")
	}
	if !strings.Contains(out, "<svg ") || !strings.Contains(out, "<polyline") {
		t.Fatalf("H5 report must contain inline SVG trend chart")
	}
	if strings.Contains(out, `<script>alert("xss")</script>`) {
		t.Fatalf("H5 report failed to escape HTML note")
	}
	for _, want := range []string{"清晨", "晚上", "偏低预警", "氨氯地平", "络活喜", "@media print"} {
		if !strings.Contains(out, want) {
			t.Errorf("H5 report missing expected content %q", want)
		}
	}
	if bundle.Summary.AvgHR != 70 || !bundle.Summary.HasHR {
		t.Fatalf("expected share summary AvgHR=70 ignoring nil, got %+v", bundle.Summary)
	}

	bundle.Meta = map[string]interface{}{"expiresAtText": "长期有效"}
	neverExpiresHTML := renderShareReportHTML(bundle)
	if !strings.Contains(neverExpiresHTML, "长期有效（分享者可随时取消）") {
		t.Fatalf("expected never-expiring report HTML to show 长期有效（分享者可随时取消）")
	}
	if strings.Contains(neverExpiresHTML, "链接有效期至：") {
		t.Fatalf("never-expiring report HTML must NOT contain 链接有效期至：")
	}
}

func TestExtractShareToken(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "html link",
			in:   "https://bbflow.quant67.com/share/html/0123456789abcdef0123456789abcdef",
			want: "0123456789abcdef0123456789abcdef",
		},
		{
			name: "api view link uppercase",
			in:   "https://bbflow.quant67.com/api/share/view/ABCDEF0123456789ABCDEF0123456789?page=1",
			want: "abcdef0123456789abcdef0123456789",
		},
		{
			name: "miniprogram path",
			in:   "/pages/viewer/viewer?token=0123456789abcdef0123456789abcdef",
			want: "0123456789abcdef0123456789abcdef",
		},
		{
			name: "mixed Chinese message",
			in:   "爸爸分享了血压：https://bbflow.quant67.com/share/html/a1b2c3d4e5f60718293a4b5c6d7e8f90 请打开查看",
			want: "a1b2c3d4e5f60718293a4b5c6d7e8f90",
		},
		{
			name: "pure token uppercase with whitespace",
			in:   "  A1B2C3D4E5F60718293A4B5C6D7E8F90  ",
			want: "a1b2c3d4e5f60718293a4b5c6d7e8f90",
		},
		{
			name: "inline token with punctuation",
			in:   "分享码：a1b2c3d4e5f60718293a4b5c6d7e8f90。",
			want: "a1b2c3d4e5f60718293a4b5c6d7e8f90",
		},
		{
			name: "6-digit care code is not share token",
			in:   "123456",
			want: "",
		},
		{
			name: "invalid input",
			in:   "hello world",
			want: "",
		},
	}

	for _, tc := range cases {
		if got := ExtractShareToken(tc.in); got != tc.want {
			t.Errorf("%s: ExtractShareToken(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestResolveCaredDisplayName(t *testing.T) {
	cases := []struct {
		origin, nick, remark, want string
	}{
		{"本人", "微信昵称", "爸爸", "爸爸"},
		{"外婆", "微信昵称", "", "外婆"},
		{"本人", "张叔叔", "", "张叔叔"},
		{"本人", "", "", "本人"},
		{"", "", "   ", "家人"},
	}

	for _, tc := range cases {
		if got := resolveCaredDisplayName(tc.origin, tc.nick, tc.remark); got != tc.want {
			t.Errorf("resolveCaredDisplayName(%q, %q, %q) = %q, want %q",
				tc.origin, tc.nick, tc.remark, got, tc.want)
		}
	}
}

func TestEscapeCsv(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"plain", "plain"},
		{"a,b", `"a,b"`},
		{`say "hi"`, `"say ""hi"""`},
		{"line1\nline2", "\"line1\nline2\""},
		{"line1\r\nline2", "\"line1\r\nline2\""},
	}
	for _, tc := range cases {
		if got := escapeCsv(tc.in); got != tc.want {
			t.Errorf("escapeCsv(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeProfileRelation(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", ""},
		{"   \t\n ", ""},
		{"伴侣", "伴侣"},
		{"  女儿  ", "女儿"},
		{"外婆", "外婆"},
		{"室友", "室友"},
		{"一二三四五六七八九十甲乙丙丁戊己庚辛壬癸子丑", "一二三四五六七八九十甲乙丙丁戊己庚辛壬癸"},
	}
	for _, tc := range cases {
		if got := normalizeProfileRelation(tc.in); got != tc.want {
			t.Errorf("normalizeProfileRelation(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
