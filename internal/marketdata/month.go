package marketdata

import "fmt"

// month is one YYYY-MM archive month. Binance publishes one archive per month,
// so the month is the natural unit of work and idempotency.
type month struct {
	year uint16
	num  uint8
}

func newMonth(year uint16, number uint8) (month, error) {
	if number < 1 || number > 12 {
		return month{}, fmt.Errorf("month out of range: %d", number)
	}
	if year < 2020 {
		return month{}, fmt.Errorf("year %d is before the USD-M archive (2020)", year)
	}
	return month{year: year, num: number}, nil
}

func parseMonth(text string) (month, error) {
	if len(text) != 7 || text[4] != '-' || !allDigits(text[:4]) || !allDigits(text[5:]) {
		return month{}, fmt.Errorf("month must be YYYY-MM, got %q", text)
	}
	year, err := parseUint16(text[:4])
	if err != nil {
		return month{}, fmt.Errorf("bad year in %q", text)
	}
	number, err := parseUint8(text[5:])
	if err != nil {
		return month{}, fmt.Errorf("bad month in %q", text)
	}
	return newMonth(year, number)
}

func (m month) String() string { return fmt.Sprintf("%04d-%02d", m.year, m.num) }

func (m month) next() month {
	if m.num == 12 {
		return month{year: m.year + 1, num: 1}
	}
	return month{year: m.year, num: m.num + 1}
}

func (m month) previous() (month, bool) {
	if m.num == 1 {
		if m.year <= 2020 {
			return month{}, false
		}
		return month{year: m.year - 1, num: 12}, true
	}
	return month{year: m.year, num: m.num - 1}, true
}

func (m month) minusMonths(count int) (month, bool) {
	cursor := m
	for range count {
		next, ok := cursor.previous()
		if !ok {
			return month{}, false
		}
		cursor = next
	}
	return cursor, true
}

func (m month) before(other month) bool {
	return m.year < other.year || m.year == other.year && m.num < other.num
}

// monthFromUnixMilli maps a timestamp to the UTC month that contains it.
func monthFromUnixMilli(ms int64) (month, error) {
	days := floorDiv64(ms, 86_400_000)
	year, number, _ := civilFromDays(days)
	if year < 0 || year > 65535 {
		return month{}, fmt.Errorf("year out of range: %d", year)
	}
	return newMonth(uint16(year), uint8(number))
}

// civilFromDays is Howard Hinnant's civil_from_days in integer arithmetic.
func civilFromDays(days int64) (int64, int64, int64) {
	z := days + 719_468
	era := z / 146_097
	if z < 0 && z%146_097 != 0 {
		era--
	}
	doe := z - era*146_097
	yoe := (doe - doe/1460 + doe/36_524 - doe/146_096) / 365
	year := yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	day := doy - (153*mp+2)/5 + 1
	number := mp + 3
	if mp >= 10 {
		number = mp - 9
	}
	if number <= 2 {
		year++
	}
	return year, number, day
}

func monthsBetween(from, to month) []month {
	var months []month
	for cursor := from; !to.before(cursor); cursor = cursor.next() {
		months = append(months, cursor)
	}
	return months
}

func floorDiv64(a, b int64) int64 {
	quotient := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		quotient--
	}
	return quotient
}

func parseUint16(text string) (uint16, error) {
	var value uint16
	for index := 0; index < len(text); index++ {
		digit := text[index] - '0'
		if digit > 9 || value > (^uint16(0)-uint16(digit))/10 {
			return 0, fmt.Errorf("bad number %q", text)
		}
		value = value*10 + uint16(digit)
	}
	return value, nil
}

func parseUint8(text string) (uint8, error) {
	var value uint8
	for index := 0; index < len(text); index++ {
		digit := text[index] - '0'
		if digit > 9 || value > (^uint8(0)-digit)/10 {
			return 0, fmt.Errorf("bad number %q", text)
		}
		value = value*10 + digit
	}
	return value, nil
}
