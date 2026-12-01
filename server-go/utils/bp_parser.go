package utils

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type BPResult struct {
	Systolic           *int    `json:"systolic,omitempty"`
	Diastolic          *int    `json:"diastolic,omitempty"`
	HeartRate          *int    `json:"heartRate,omitempty"`
	Confidence         float64 `json:"confidence"`
	ExtractionStrategy string  `json:"extractionStrategy"`
}

type parsedItem struct {
	Value    int
	Top      int
	Original string
}

var (
	// Date and time patterns that must be stripped/ignored before extracting BP numbers
	reFullDate     = regexp.MustCompile(`\b\d{4}\s*[-/.年]\s*\d{1,2}\s*[-/.月]\s*\d{1,2}[日]?\b`)
	reChineseDate  = regexp.MustCompile(`\d{1,2}\s*月\s*\d{1,2}\s*日?`)
	reTimeWithAMPM = regexp.MustCompile(`(?i)\b(?:AM|PM)\s*\d{1,2}\s*[:：]\s*\d{2}(?:\s*[:：]\s*\d{2})?\b`)
	reTime         = regexp.MustCompile(`(?i)\b\d{1,2}\s*[:：]\s*\d{2}(?:\s*[:：]\s*\d{2})?(?:\s*(?:AM|PM))?\b`)
	reHyphenDate   = regexp.MustCompile(`\b(?:0?[1-9]|1[0-2])\s*[-–—]\s*(?:0?[1-9]|[12]\d|3[01])\b`)
	reHyphenDM     = regexp.MustCompile(`\b(?:0?[1-9]|[12]\d|3[01])\s*[-–—]\s*(?:0?[1-9]|1[0-2])\b`)
	reSlashMD      = regexp.MustCompile(`\b(?:0?[1-9]|1[0-2])\s*/\s*(?:0?[1-9]|[12]\d|3[01])\b`)
	reSlashDM      = regexp.MustCompile(`\b(?:0?[1-9]|[12]\d|3[01])\s*/\s*(?:0?[1-9]|1[0-2])\b`)

	// Slash-separated BP strings such as "120/80", "120 / 80 mmHg", "120/80/72"
	reSlashBP3 = regexp.MustCompile(`\b(\d{2,3})\s*/\s*(\d{2,3})\s*/\s*(\d{2,3})\b`)
	reSlashBP2 = regexp.MustCompile(`\b(\d{2,3})\s*/\s*(\d{2,3})\b`)

	reNonNum     = regexp.MustCompile(`[^\d.]`)
	reSysKeyword = regexp.MustCompile(`(?i)SYS|HIG|收缩|高压`)
	reDiaKeyword = regexp.MustCompile(`(?i)DIA|LOW|舒张|低压`)
	rePulKeyword = regexp.MustCompile(`(?i)PUL|HR|RATE|心率|脉搏|MIN`)
)

// stripDateTimeTokens removes date and clock time fragments so strings like
// "2026-11-22", "01-25", "11/22", "08:30", or "12:45" are never mistaken for BP values.
func stripDateTimeTokens(raw string) string {
	s := strings.TrimSpace(raw)
	s = reFullDate.ReplaceAllString(s, " ")
	s = reChineseDate.ReplaceAllString(s, " ")
	s = reTimeWithAMPM.ReplaceAllString(s, " ")
	s = reTime.ReplaceAllString(s, " ")
	s = reHyphenDate.ReplaceAllString(s, " ")
	s = reHyphenDM.ReplaceAllString(s, " ")
	s = reSlashMD.ReplaceAllString(s, " ")
	s = reSlashDM.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func inBPRange(v int) bool {
	return v >= 30 && v <= 300
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func ParseBPData(wordsResult []OCRResult) BPResult {
	result := BPResult{}
	if len(wordsResult) == 0 {
		return result
	}

	var numbers []parsedItem
	var texts []struct {
		Text string
		Top  int
	}

	var slashSys, slashDia, slashHR *int

	for _, item := range wordsResult {
		cleaned := stripDateTimeTokens(item.Words)
		if cleaned == "" {
			continue
		}

		// Handle slash-separated 3-part BP string like "120/80/72"
		if m3 := reSlashBP3.FindStringSubmatch(cleaned); len(m3) == 4 {
			a, err1 := strconv.Atoi(m3[1])
			b, err2 := strconv.Atoi(m3[2])
			c, err3 := strconv.Atoi(m3[3])
			if err1 == nil && err2 == nil && err3 == nil && inBPRange(a) && inBPRange(b) && inBPRange(c) {
				sys, dia := a, b
				if sys < dia {
					sys, dia = dia, sys
				}
				hr := c
				slashSys = &sys
				slashDia = &dia
				slashHR = &hr
				continue
			}
		}

		// Handle slash-separated 2-part BP string like "120/80" or "85/55 mmHg"
		if m2 := reSlashBP2.FindStringSubmatch(cleaned); len(m2) == 3 {
			a, err1 := strconv.Atoi(m2[1])
			b, err2 := strconv.Atoi(m2[2])
			if err1 == nil && err2 == nil && inBPRange(a) && inBPRange(b) {
				sys, dia := a, b
				if sys < dia {
					sys, dia = dia, sys
				}
				if slashSys == nil {
					slashSys = &sys
					slashDia = &dia
				} else {
					numbers = append(numbers,
						parsedItem{Value: sys, Top: item.Location.Top, Original: item.Words},
						parsedItem{Value: dia, Top: item.Location.Top + 1, Original: item.Words},
					)
				}
				continue
			}
		}

		cleanText := reNonNum.ReplaceAllString(cleaned, "")
		if val, err := strconv.ParseFloat(cleanText, 64); err == nil && cleanText != "" {
			numbers = append(numbers, parsedItem{
				Value:    int(val),
				Top:      item.Location.Top,
				Original: item.Words,
			})
		} else {
			texts = append(texts, struct {
				Text string
				Top  int
			}{
				Text: strings.ToUpper(cleaned),
				Top:  item.Location.Top,
			})
		}
	}

	// Filter by reasonable range (30-300)
	var validNumbers []parsedItem
	for _, n := range numbers {
		if inBPRange(n.Value) {
			validNumbers = append(validNumbers, n)
		}
	}

	// Sort by vertical position
	sort.Slice(validNumbers, func(i, j int) bool {
		return validNumbers[i].Top < validNumbers[j].Top
	})

	usedIdx := make(map[int]bool)

	// Strategy A: Keyword anchoring
	findNearestNumber := func(pattern *regexp.Regexp) *int {
		bestIdx := -1
		bestDist := 1 << 30
		for _, t := range texts {
			if pattern.MatchString(t.Text) {
				for idx, n := range validNumbers {
					if usedIdx[idx] {
						continue
					}
					verticalDist := n.Top - t.Top
					if verticalDist > -10 && verticalDist < 150 {
						d := absInt(verticalDist)
						if d < bestDist {
							bestDist = d
							bestIdx = idx
						}
					}
				}
			}
		}
		if bestIdx >= 0 {
			usedIdx[bestIdx] = true
			val := validNumbers[bestIdx].Value
			return &val
		}
		return nil
	}

	result.Systolic = findNearestNumber(reSysKeyword)
	result.Diastolic = findNearestNumber(reDiaKeyword)
	result.HeartRate = findNearestNumber(rePulKeyword)

	if result.Systolic != nil && result.Diastolic != nil && result.HeartRate != nil {
		if *result.Systolic < *result.Diastolic {
			*result.Systolic, *result.Diastolic = *result.Diastolic, *result.Systolic
		}
		result.ExtractionStrategy = "keyword"
		result.Confidence = 0.9
		return result
	}

	keywordPartial := result.Systolic != nil || result.Diastolic != nil || result.HeartRate != nil

	// Strategy A2: Slash-separated BP pair (e.g. "120/80")
	slashMatched := false
	if slashSys != nil && slashDia != nil {
		if result.Systolic == nil {
			v := *slashSys
			result.Systolic = &v
			slashMatched = true
		}
		if result.Diastolic == nil {
			v := *slashDia
			result.Diastolic = &v
			slashMatched = true
		}
		if slashHR != nil && result.HeartRate == nil {
			v := *slashHR
			result.HeartRate = &v
		}
	}

	// Strategy B: Positional inference from unused numbers
	var unusedNumbers []parsedItem
	for idx, n := range validNumbers {
		if !usedIdx[idx] {
			unusedNumbers = append(unusedNumbers, n)
		}
	}

	if result.Systolic == nil && len(unusedNumbers) > 0 {
		// Prefer > 80 first so a top heart rate (e.g. 72) is not chosen over systolic (e.g. 125)
		for i, n := range unusedNumbers {
			if n.Value > 80 {
				val := n.Value
				result.Systolic = &val
				unusedNumbers = append(unusedNumbers[:i], unusedNumbers[i+1:]...)
				break
			}
		}
		// Fallback for hypotension readings where systolic <= 80 (e.g. 78/50)
		if result.Systolic == nil {
			for i, n := range unusedNumbers {
				if n.Value >= 60 {
					val := n.Value
					result.Systolic = &val
					unusedNumbers = append(unusedNumbers[:i], unusedNumbers[i+1:]...)
					break
				}
			}
		}
	}

	if result.Diastolic == nil && len(unusedNumbers) > 0 {
		for i, n := range unusedNumbers {
			if result.Systolic == nil || n.Value < *result.Systolic {
				val := n.Value
				result.Diastolic = &val
				unusedNumbers = append(unusedNumbers[:i], unusedNumbers[i+1:]...)
				break
			}
		}
	}

	if result.HeartRate == nil && len(unusedNumbers) > 0 {
		val := unusedNumbers[0].Value
		result.HeartRate = &val
	}

	// Sanity check: swap if systolic < diastolic
	if result.Systolic != nil && result.Diastolic != nil && *result.Systolic < *result.Diastolic {
		*result.Systolic, *result.Diastolic = *result.Diastolic, *result.Systolic
	}

	// Compute confidence score
	switch {
	case slashMatched && keywordPartial:
		result.ExtractionStrategy = "keyword+slash"
		result.Confidence = 0.85
	case slashMatched:
		result.ExtractionStrategy = "slash"
		result.Confidence = 0.85
	case keywordPartial:
		result.ExtractionStrategy = "keyword+positional"
		result.Confidence = 0.7
	default:
		result.ExtractionStrategy = "positional"
		result.Confidence = 0.5
	}

	fields := 0
	if result.Systolic != nil {
		fields++
	}
	if result.Diastolic != nil {
		fields++
	}
	if result.HeartRate != nil {
		fields++
	}
	if fields < 2 {
		result.Confidence *= 0.5
	}

	return result
}
