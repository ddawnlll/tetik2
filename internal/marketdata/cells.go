package marketdata

// cellOf floors a timestamp to the five-minute cell that contains it.
func cellOf(atMS int64) int64 {
	return floorDiv64(atMS, archiveCellMS) * archiveCellMS
}

func nextCell(cellMS int64) int64 {
	if cellMS > 1<<62 {
		return cellMS
	}
	return cellMS + archiveCellMS
}

// cellsBetween returns every cell in [from, to], both bounds floored.
func cellsBetween(fromMS, toMS int64) []int64 {
	cell := cellOf(fromMS)
	last := cellOf(toMS)
	var cells []int64
	for cell <= last {
		cells = append(cells, cell)
		cell = nextCell(cell)
	}
	return cells
}

// windowOfHours ends on the last completed cell so the cell still being
// written is not reported as a gap.
func windowOfHours(nowMS, hours int64) (int64, int64) {
	span := hours * 3_600_000
	from := nowMS - span
	to := cellOf(nowMS) - archiveCellMS
	return from, to
}
