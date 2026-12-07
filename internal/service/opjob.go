package service

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

// OperationJob tracks a user-initiated async operation (commit, branch creation).
type OperationJob struct {
	ID        string    `json:"job_id"`
	Status    string    `json:"status"`               // queued, running, completed, failed
	Step      string    `json:"step,omitempty"`       // progress description
	Result    any       `json:"result,omitempty"`     // typed result on completion
	Error     string    `json:"error,omitempty"`      // error message on failure
	ErrorCode string    `json:"error_code,omitempty"` // machine-readable code
	CreatedAt time.Time `json:"-"`
	UserID    int64     `json:"-"`
}

// OpJobStore is an in-memory store for operation jobs with TTL eviction.
type OpJobStore struct {
	mu      sync.RWMutex
	jobs    map[string]*OperationJob
	ttl     time.Duration
	maxJobs int
	stop    chan struct{}
}

func NewOpJobStore(ttl time.Duration) *OpJobStore {
	s := &OpJobStore{
		jobs:    make(map[string]*OperationJob),
		ttl:     ttl,
		maxJobs: 10000,
		stop:    make(chan struct{}),
	}
	go s.evictionLoop()
	return s
}

// Close stops the eviction loop.
func (s *OpJobStore) Close() {
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
}

func (s *OpJobStore) Create(userID int64) (OperationJob, error) {
	id := generateJobID()
	job := &OperationJob{
		ID:        id,
		Status:    "queued",
		CreatedAt: time.Now(),
		UserID:    userID,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.jobs) >= s.maxJobs {
		return OperationJob{}, fmt.Errorf("job store full (%d jobs)", s.maxJobs)
	}
	s.jobs[id] = job
	return *job, nil
}

func (s *OpJobStore) Get(id string) (OperationJob, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	job, ok := s.jobs[id]
	if !ok {
		return OperationJob{}, false
	}
	return *job, true
}

func (s *OpJobStore) GetForUser(id string, userID int64) (OperationJob, bool) {
	job, ok := s.Get(id)
	if !ok || job.UserID != userID {
		return OperationJob{}, false
	}
	return job, true
}

func (s *OpJobStore) SetRunning(id, step string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job, ok := s.jobs[id]; ok {
		job.Status = "running"
		job.Step = step
	}
}

func (s *OpJobStore) SetCompleted(id string, result any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job, ok := s.jobs[id]; ok {
		job.Status = "completed"
		job.Result = result
		job.Step = ""
	}
}

func (s *OpJobStore) SetFailed(id, errMsg, errCode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job, ok := s.jobs[id]; ok {
		job.Status = "failed"
		job.Error = errMsg
		job.ErrorCode = errCode
		job.Step = ""
	}
}

func (s *OpJobStore) evictExpired() {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := time.Now().Add(-s.ttl)
	for id, job := range s.jobs {
		if job.CreatedAt.Before(cutoff) {
			delete(s.jobs, id)
		}
	}
}

func (s *OpJobStore) evictionLoop() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.evictExpired()
		case <-s.stop:
			return
		}
	}
}

func generateJobID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "job_" + hex.EncodeToString(b)
}
