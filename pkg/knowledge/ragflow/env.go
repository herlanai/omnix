package ragflow

import (
	"os"
	"strings"
)

// FromEnv builds the opt-in client used by the examples. It never uses an
// LLM credential or makes a request until the host calls Search.
func FromEnv() (*Client, error) {
	ids := func(key string) []string {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			return nil
		}
		list := strings.Split(raw, ",")
		for i := range list {
			list[i] = strings.TrimSpace(list[i])
		}
		return list
	}
	return New(Config{
		BaseURL:     os.Getenv("RAGFLOW_BASE_URL"),
		APIKey:      os.Getenv("RAGFLOW_API_KEY"),
		DatasetIDs:  ids("RAGFLOW_DATASET_IDS"),
		DocumentIDs: ids("RAGFLOW_DOCUMENT_IDS"),
	})
}
