package debug

import (
	"encoding/json"
	"os"
	"time"
)

func logPath() string {
	if p := os.Getenv("DEBUG_AGENT_LOG"); p != "" {
		return p
	}
	return "/Users/viveksharma172000icloud.com/Documents/order-purchase-pipeline/.cursor/debug-622682.log"
}

// Log appends one NDJSON debug line for this session (debug mode only).
func Log(hypothesisID, location, message string, data map[string]any) {
	// #region agent log
	f, err := os.OpenFile(logPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	payload := map[string]any{
		"sessionId":    "622682",
		"hypothesisId": hypothesisID,
		"location":     location,
		"message":      message,
		"data":         data,
		"timestamp":    time.Now().UnixMilli(),
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = f.Write(append(b, '\n'))
	// #endregion
}