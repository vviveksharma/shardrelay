package debug

import (
	"encoding/json"
	"os"
	"time"
)

func logPath() string {
	return os.Getenv("DEBUG_AGENT_LOG")
}

// Log appends one NDJSON debug line for this session (debug mode only).
func Log(hypothesisID, location, message string, data map[string]any) {
	// #region agent log
	path := logPath()
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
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