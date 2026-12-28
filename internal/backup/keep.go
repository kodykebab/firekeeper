package backup

import (
	"fmt"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// kept returns the IDs of the backups that stay: the newest one, and the newest one of each day, week and month that
// has a backup, as many as the user wants. The list starts with the newest backup.
func kept(backups []model.Backup, keep model.Keep) []string {
	var ids []string
	for _, rule := range []struct {
		count  int
		period func(time.Time) string
	}{
		{1, func(at time.Time) string { return "" }},
		{keep.Daily, func(at time.Time) string { return at.Format(time.DateOnly) }},
		{keep.Weekly, func(at time.Time) string { year, week := at.ISOWeek(); return fmt.Sprint(year, "/", week) }},
		{keep.Monthly, func(at time.Time) string { return at.Format("2006-01") }},
	} {
		var periods []string
		for _, backup := range backups {
			period := rule.period(backup.At.UTC())
			if len(periods) == rule.count {
				break
			}
			if !slices.Contains(periods, period) {
				periods, ids = append(periods, period), append(ids, backup.ID)
			}
		}
	}
	return ids
}
