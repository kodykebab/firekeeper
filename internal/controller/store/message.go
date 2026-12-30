package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/model"
)

// maximumMessages limits what waits for one channel.
const maximumMessages = 100

// ChannelFilter selects new problems. An empty filter accepts everything.
type ChannelFilter struct {
	ErrorsOnly bool     `json:"errors_only,omitempty"`
	Categories []string `json:"categories,omitempty"`
	Stacks     []string `json:"stacks,omitempty"`
}

// Channel gets messages. The content is encrypted.
type Channel struct {
	Name    string
	Content []byte
	Filter  ChannelFilter
	SentAt  time.Time
	// Problem says why the last message did not arrive.
	Problem string
}

// Problem is a problem that the controller sees, or saw until a moment ago.
type Problem struct {
	model.Problem
	Since time.Time `json:"since"`
	// GoodSince is zero while the problem lasts.
	GoodSince time.Time `json:"good_since,omitzero"`
	Reported  bool      `json:"reported"`
}

// WaitingMessage is a message that a channel did not get yet.
type WaitingMessage struct {
	Sequence int64
	Channel  string
	model.Message
}

// Channels returns all channels.
func (t *Tx) Channels() ([]Channel, error) {
	rows, err := t.tx.Query("SELECT name, content, sent_at, problem, filter FROM channels ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var channels []Channel
	for rows.Next() {
		var channel Channel
		var sentAt int64
		var filter string
		if err := rows.Scan(&channel.Name, &channel.Content, &sentAt, &channel.Problem, &filter); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(filter), &channel.Filter); err != nil {
			return nil, err
		}
		channel.SentAt = timeOf(sentAt)
		channels = append(channels, channel)
	}
	return channels, rows.Err()
}

// SaveChannel adds or replaces a channel that just got a message.
func (t *Tx) SaveChannel(name string, content []byte) error {
	return t.exec(nil, `INSERT INTO channels (name, content, sent_at) VALUES (?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET content = excluded.content, sent_at = excluded.sent_at, problem = ''`, name, content, milliseconds(t.now))
}

// FilterChannel changes future routing without replacing credentials or a delivery receipt.
func (t *Tx) FilterChannel(name string, filter ChannelFilter) error {
	content, err := json.Marshal(filter)
	if err != nil {
		return err
	}
	return t.exec(ErrNotFound, "UPDATE channels SET filter = ? WHERE name = ?", string(content), name)
}

// PendingChannel returns the encrypted destination while an alert or recovery is pending.
func (t *Tx) PendingChannel(name string) (*Channel, error) {
	channel := Channel{Name: name}
	err := t.tx.QueryRow(`SELECT content FROM channels WHERE name = ?1 AND
 (EXISTS(SELECT 1 FROM messages WHERE channel = ?1) OR EXISTS(SELECT 1 FROM problem_channels WHERE channel = ?1))`, name).Scan(&channel.Content)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &channel, err
}

// RemoveChannel forgets a channel and the messages that wait for it.
func (t *Tx) RemoveChannel(name string) error {
	return t.exec(ErrNotFound, "DELETE FROM channels WHERE name = ?", name)
}

// Problems returns the known problems by their ID.
func (t *Tx) Problems() (map[string]Problem, error) {
	rows, err := t.tx.Query("SELECT id, content FROM problems")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	problems := map[string]Problem{}
	for rows.Next() {
		var id, content string
		if err := rows.Scan(&id, &content); err != nil {
			return nil, err
		}
		var problem Problem
		if err := json.Unmarshal([]byte(content), &problem); err != nil {
			return nil, err
		}
		problems[id] = problem
	}
	return problems, rows.Err()
}

// SaveProblem adds or replaces a problem.
func (t *Tx) SaveProblem(id string, problem Problem) error {
	content, err := json.Marshal(problem)
	if err != nil {
		return err
	}
	return t.exec(nil, "INSERT INTO problems VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET content = excluded.content", id, string(content))
}

// RemoveProblem forgets a problem.
func (t *Tx) RemoveProblem(id string) error {
	return t.exec(ErrNotFound, "DELETE FROM problems WHERE id = ?", id)
}

// ReportTo records who should hear when a problem ends.
func (t *Tx) ReportTo(id, channel string) error {
	return t.exec(nil, "INSERT INTO problem_channels (problem, channel) VALUES (?, ?)", id, channel)
}

// Recipients returns the channels that still exist from the original report.
func (t *Tx) Recipients(id string) ([]string, error) {
	rows, err := t.tx.Query("SELECT channel FROM problem_channels WHERE problem = ?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// AddMessages queues one batch per destination and trims each queue separately.
func (t *Tx) AddMessages(messages map[string]*model.Message) error {
	if len(messages) == 0 {
		return nil
	}
	for name, message := range messages {
		message.ID, message.Time = uuid.NewString(), t.now
		content, err := json.Marshal(message)
		if err != nil {
			return err
		}
		if err := t.exec(nil, "INSERT INTO messages (channel, content, created_at) VALUES (?, ?, ?)", name, string(content), milliseconds(t.now)); err != nil {
			return err
		}
	}
	_, err := t.tx.Exec(`DELETE FROM messages WHERE sequence IN (
		SELECT sequence FROM (SELECT sequence, row_number() OVER (PARTITION BY channel ORDER BY sequence DESC) AS age FROM messages) WHERE age > ?)`, maximumMessages)
	return err
}

// WaitingMessages returns the messages that wait, the oldest first.
func (t *Tx) WaitingMessages() ([]WaitingMessage, error) {
	rows, err := t.tx.Query("SELECT sequence, channel, content FROM messages ORDER BY sequence")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var messages []WaitingMessage
	for rows.Next() {
		var message WaitingMessage
		var content string
		if err := rows.Scan(&message.Sequence, &message.Channel, &content); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(content), &message.Message); err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}
	return messages, rows.Err()
}

// SaveDelivery saves how the delivery of a message ended. A message with a problem continues to wait.
func (t *Tx) SaveDelivery(message WaitingMessage, problem string) error {
	var pending bool
	if err := t.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM messages WHERE sequence = ? AND channel = ?)", message.Sequence, message.Channel).Scan(&pending); err != nil || !pending {
		return err
	}
	if problem != "" {
		return t.exec(nil, "UPDATE channels SET problem = ? WHERE name = ?", problem, message.Channel)
	}
	if _, err := t.tx.Exec("DELETE FROM messages WHERE sequence = ?", message.Sequence); err != nil {
		return err
	}
	return t.exec(nil, "UPDATE channels SET problem = '', sent_at = ? WHERE name = ?", milliseconds(t.now), message.Channel)
}

// sleepKinds are the events that say whether a node sleeps.
const sleepKinds = "('node.sleep', 'node.connected', 'node.wake_failed')"

// AnnouncedSleep returns when a node said that it goes to sleep, or zero when something else happened since.
func (t *Tx) AnnouncedSleep(node string) (time.Time, error) {
	var kind string
	var at int64
	err := t.tx.QueryRow("SELECT kind, time FROM events WHERE node = ? AND kind IN "+sleepKinds+" ORDER BY id DESC LIMIT 1", node).Scan(&kind, &at)
	if errors.Is(err, sql.ErrNoRows) || err == nil && kind != "node.sleep" {
		return time.Time{}, nil
	}
	return timeOf(at), err
}
