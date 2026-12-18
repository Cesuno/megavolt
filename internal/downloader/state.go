package downloader

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sync"

	mcrypto "megavolt/internal/crypto"
)

// State tracks completed download chunks and their 16-byte MACs for crash-safe resume.
type State struct {
	mu          sync.Mutex
	path        string
	URL         string              `json:"url"`
	FileName    string              `json:"file_name"`
	FileSize    int64               `json:"file_size"`
	FileKeyHash string              `json:"file_key_hash"`
	ChunkMiB    int                 `json:"chunk_mib"`
	TotalChunks int                 `json:"total_chunks"`
	Completed   map[int][][16]byte  `json:"completed"`
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// LoadOrCreateState loads a valid resume state matching the target file, or creates a fresh state.
func LoadOrCreateState(
	statePath, partPath, linkURL, fileName string,
	fileSize int64,
	fileKey string,
	chunkMiB, totalChunks int,
	resume bool,
) (*State, bool) {
	kh := hashKey(fileKey)
	fresh := &State{
		path:        statePath,
		URL:         linkURL,
		FileName:    fileName,
		FileSize:    fileSize,
		FileKeyHash: kh,
		ChunkMiB:    chunkMiB,
		TotalChunks: totalChunks,
		Completed:   make(map[int][][16]byte),
	}

	if !resume {
		return fresh, false
	}

	partStat, err := os.Stat(partPath)
	if err != nil || partStat.Size() != fileSize {
		return fresh, false
	}

	raw, err := os.ReadFile(statePath)
	if err != nil {
		return fresh, false
	}

	var loaded State
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return fresh, false
	}
	if loaded.FileSize != fileSize ||
		loaded.FileKeyHash != kh ||
		loaded.ChunkMiB != chunkMiB ||
		loaded.TotalChunks != totalChunks ||
		loaded.Completed == nil {
		return fresh, false
	}
	loaded.path = statePath
	return &loaded, len(loaded.Completed) > 0
}

// IsCompleted reports whether chunkIdx has already been persisted.
func (s *State) IsCompleted(chunkIdx int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.Completed[chunkIdx]
	return ok
}

// MarkCompleted records a completed chunk's MACs and atomically flushes the state file.
func (s *State) MarkCompleted(chunkIdx int, macs [][16]byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([][16]byte, len(macs))
	copy(cp, macs)
	s.Completed[chunkIdx] = cp
	return s.saveLocked()
}

// CompletedBytes sums the byte sizes of all completed chunks.
func (s *State) CompletedBytes(chunks []mcrypto.DownloadChunk) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var total int64
	for _, ch := range chunks {
		if _, ok := s.Completed[ch.Index]; ok {
			total += ch.Size
		}
	}
	return total
}

// AllMACs collects the ordered slice of all 16-byte MAC-chunk MACs if every download chunk is complete.
func (s *State) AllMACs(chunks []mcrypto.DownloadChunk) ([][16]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var all [][16]byte
	for _, ch := range chunks {
		macs, ok := s.Completed[ch.Index]
		if !ok || len(macs) != len(ch.MACChunks) {
			return nil, errors.New("incomplete chunk state")
		}
		all = append(all, macs...)
	}
	return all, nil
}

// Remove deletes the sidecar state file.
func (s *State) Remove() error {
	if s.path == "" {
		return nil
	}
	err := os.Remove(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (s *State) saveLocked() error {
	if s.path == "" {
		return nil
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
