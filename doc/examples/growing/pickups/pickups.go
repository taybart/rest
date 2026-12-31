// Package pickups counts where drivers pick people up. It's plain Go: it doesn't know about
// rest or lua, so it can be tested, benchmarked, and used by other programs.
package pickups

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

const (
	size = 16    // the grid is size x size
	city = 15000 // the city is 15km x 15km, x and y are meters
)

// Grid is where driver picks people up before an hour: counts, row by row.
func Grid(ctx context.Context, db *sql.DB, driver, before int) ([]int, error) {
	rows, err := db.QueryContext(ctx, "select at from pickups where driver = ?", driver)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]int, size*size)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var at [3]int // x, y, hour
		if err := json.Unmarshal(raw, &at); err != nil {
			return nil, fmt.Errorf("pickup: %w", err)
		}
		if at[2] < before {
			out[at[1]*size/city*size+at[0]*size/city]++
		}
	}
	return out, rows.Err()
}
