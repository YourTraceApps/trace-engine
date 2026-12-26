package store

// AddUsageOn is AddUsage for a given day (YYYY-MM-DD), for tests.
func (s *Store) AddUsageOn(grantID, day string, promptTokens, completionTokens int64) error {
	_, err := s.db.Exec(`INSERT INTO usage (grant_id, day, requests, prompt_tokens, completion_tokens)
		VALUES (?, ?, 1, ?, ?)
		ON CONFLICT (grant_id, day) DO UPDATE SET
			requests = requests + 1,
			prompt_tokens = prompt_tokens + excluded.prompt_tokens,
			completion_tokens = completion_tokens + excluded.completion_tokens`,
		grantID, day, promptTokens, completionTokens)
	return err
}

// UsageRowsBeforeForTest counts the usage rows of days before day, the
// carried totals (CarriedDay) aside.
func (s *Store) UsageRowsBeforeForTest(day string) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM usage WHERE day < ? AND day != ?`, day, CarriedDay).Scan(&n)
	return n
}
