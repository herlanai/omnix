// Package knowledge provides scoped knowledge search and citation tools for
// OmniX agents. A Retriever can be shared. Create a Session per conversation.
package knowledge

import "context"

// Chunk contains a source passage, its original identifiers and a
// provider-specific relevance score. Scores from different providers need
// not be comparable. Higher ranked passages come first.
type Chunk struct {
	ID         string  `json:"id"`
	DatasetID  string  `json:"dataset_id,omitempty"`
	DocumentID string  `json:"document_id"`
	Title      string  `json:"title"`
	Content    string  `json:"content"`
	Score      float64 `json:"score"`
}

// Retriever implementations enforce access to a host-selected corpus.
// Implementations must respect cancellation and support concurrent use.
type Retriever interface {
	Search(ctx context.Context, query string, limit int) ([]Chunk, error)
}
