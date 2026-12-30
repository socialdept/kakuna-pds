package server

import (
	"context"
	"os"
	"sync"
	"time"
)

// A new account's reference hash (KakunaAccountPassword) is made by one background worker, so sign-up answers without
// waiting for scrypt, which takes as much CPU as the bcrypt hash sign-up already makes. The worker paces itself by the
// CPU the server has to spare, see kakuna_reference_hash_pace.go. Jobs wait in memory. At shutdown the worker hashes
// what is left without pausing, until KAKUNA_SHUTDOWN_TIMEOUT, and logs the accounts it could not get to. Those, and
// any lost to a crash or a full queue, are hashed at the account's next password sign-in, which kakunaLoginRequired
// asks for.
const kakunaHashQueueCap = 10000

type kakunaHashJob struct{ did, bcryptHash, password string }

type kakunaHashQueue struct {
	once    sync.Once
	jobs    chan kakunaHashJob
	mu      sync.Mutex
	waiting map[string]int    // queued jobs by DID
	current map[string]string // the bcrypt hash each account's reference hash was made for, once seen
}

var kakunaHashQueues sync.Map

func (s *Server) kakunaHashQueue() *kakunaHashQueue {
	q, _ := kakunaHashQueues.LoadOrStore(s, &kakunaHashQueue{jobs: make(chan kakunaHashJob, kakunaHashQueueCap), waiting: map[string]int{}, current: map[string]string{}})
	return q.(*kakunaHashQueue)
}

// kakunaRememberPasswordLater queues what kakunaRememberPassword does for a new account.
func (s *Server) kakunaRememberPasswordLater(did, bcryptHash, password string) {
	q := s.kakunaHashQueue()
	q.once.Do(func() {
		_, done, ok := s.kakunaStartWork()
		if !ok {
			return
		}
		go s.kakunaHashWorker(q, done)
	})
	q.mark(did, 1)
	select {
	case q.jobs <- kakunaHashJob{did, bcryptHash, password}:
	default:
		q.mark(did, -1)
		s.logger.Warn("too many reference hashes waiting, this one is made at the next sign-in", "did", did)
	}
}

func (s *Server) kakunaHashWorker(q *kakunaHashQueue, done func()) {
	defer done()
	stop := s.kakunaShutdownState().stop
	pace := kakunaHashPacer{cgroup: kakunaCgroup{dir: "/sys/fs/cgroup"}, limit: kakunaHashLoadLimit(os.Getenv)}
	made := 0
	for {
		select {
		case <-stop:
			s.kakunaDrainHashes(q)
			return
		case j := <-q.jobs:
			start := time.Now()
			s.kakunaRememberPassword(context.Background(), j.did, j.bcryptHash, j.password)
			q.mark(j.did, -1)
			if made++; len(q.jobs) == 0 {
				s.logger.Debug("made the waiting reference hashes", "count", made)
				made = 0
			}
			pace.wait(time.Since(start), stop)
		}
	}
}

// kakunaDrainHashes hashes the queued jobs without pausing, until the queue is empty or the shutdown timeout ends.
func (s *Server) kakunaDrainHashes(q *kakunaHashQueue) {
	logger := s.logger.With("name", "shutdown")
	deadline := time.Now().Add(kakunaShutdownTimeout(os.Getenv))
	hashed := 0
	for time.Now().Before(deadline) {
		select {
		case j := <-q.jobs:
			s.kakunaRememberPassword(context.Background(), j.did, j.bcryptHash, j.password)
			q.mark(j.did, -1)
			hashed++
			continue
		default:
		}
		if hashed > 0 {
			logger.Info("made the waiting reference hashes", "count", hashed)
		}
		return
	}
	var left []string
	for {
		select {
		case j := <-q.jobs:
			left = append(left, j.did)
			continue
		default:
		}
		break
	}
	logger.Warn("shutdown ended before these accounts' reference hashes were made, they are made at the next sign-in",
		"made", hashed, "left", len(left), "dids", left)
}

func (q *kakunaHashQueue) mark(did string, n int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.waiting[did] += n; q.waiting[did] <= 0 {
		delete(q.waiting, did)
	}
}

func (q *kakunaHashQueue) queued(did string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.waiting[did] > 0
}

func (q *kakunaHashQueue) made(did, bcryptHash string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.current[did] = bcryptHash
}

func (q *kakunaHashQueue) madeFor(did, bcryptHash string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.current[did] == bcryptHash
}

// kakunaMissingReferenceHash reports whether an account whose repos.password is bcryptHash has no reference hash for
// it and none is queued, so its next sign-in has to be with the password. An imported account's password is its
// reference hash. A hash seen once is remembered, so the check reads the database only until then. A failed lookup
// counts as not missing, so a database error never locks anyone out.
func (s *Server) kakunaMissingReferenceHash(ctx context.Context, did, bcryptHash string) bool {
	if bcryptHash == "" || bcryptHash == kakunaImportedPassword {
		return false
	}
	q := s.kakunaHashQueue()
	if q.queued(did) || q.madeFor(did, bcryptHash) {
		return false
	}
	var stored []string
	if err := s.db.Raw(ctx, "SELECT bcrypt_hash FROM kakuna_account_passwords WHERE did = ?", nil, did).Scan(&stored).Error; err != nil {
		return false
	}
	if len(stored) == 1 && stored[0] == bcryptHash {
		q.made(did, bcryptHash)
		return false
	}
	return true
}

// kakunaHashesWaiting is the number of reference hashes queued or being made.
func (s *Server) kakunaHashesWaiting() int {
	v, ok := kakunaHashQueues.Load(s)
	if !ok {
		return 0
	}
	q := v.(*kakunaHashQueue)
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, c := range q.waiting {
		n += c
	}
	return n
}
