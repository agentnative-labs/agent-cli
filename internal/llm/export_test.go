package llm

import "time"

func SetBaseBackoff(c *Client, d time.Duration) { c.baseBackoff = d }

var (
	EncodeResponses = encodeResponses
	HeaderPlanUsage = headerPlanUsage
)
