package model

import "time"

// Problem is something that the user must know, such as an app that does not run.
type Problem struct {
	// Name and Text form a sentence. Name alone also fits in front of "works again".
	Name     string `json:"name"`
	Text     string `json:"text"`
	Node     string `json:"node,omitempty"`
	Stack    string `json:"stack,omitempty"`
	Workload string `json:"workload,omitempty"`
}

// Message contains one channel's changes. A webhook gets it in this form.
type Message struct {
	// ID is the same when a message arrives twice.
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Title    string    `json:"title"`
	Text     string    `json:"text"`
	Problems []Problem `json:"problems,omitempty"`
	Solved   []Problem `json:"solved,omitempty"`
}
