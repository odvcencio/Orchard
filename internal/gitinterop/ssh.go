package gitinterop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/graftstore"
	"golang.org/x/crypto/ssh"
)

type SSHServer struct {
	config       *ssh.ServerConfig
	backend      *orchardBackend
	authenticate func(ctx context.Context, sshUser string, pubKey ssh.PublicKey) (int64, string, error)
	authorize    func(ctx context.Context, owner, repo string, claims *auth.Claims, write bool) error

	mu       sync.Mutex
	listener net.Listener
}

func NewSSHServer(
	signers []ssh.Signer,
	getStore func(owner, repo string) (*gotstore.RepoStore, error),
	db database.DB,
	getRepo func(ctx context.Context, owner, repo string) (int64, error),
	authenticate func(ctx context.Context, sshUser string, pubKey ssh.PublicKey) (int64, string, error),
	authorize func(ctx context.Context, owner, repo string, claims *auth.Claims, write bool) error,
	indexLineage func(ctx context.Context, repoID int64, store *gotstore.RepoStore, commitHash object.Hash) error,
) (*SSHServer, error) {
	if len(signers) == 0 {
		return nil, fmt.Errorf("at least one SSH host signer is required")
	}
	if authenticate == nil {
		return nil, fmt.Errorf("SSH authenticate callback is required")
	}
	if authorize == nil {
		return nil, fmt.Errorf("SSH authorize callback is required")
	}

	config := &ssh.ServerConfig{
		PublicKeyCallback: func(conn ssh.ConnMetadata, pubKey ssh.PublicKey) (*ssh.Permissions, error) {
			tenantID, sshUser := parseTenantSSHUser(conn.User())
			authCtx := context.Background()
			if tenantID != "" {
				authCtx = database.WithTenantID(authCtx, tenantID)
			}
			userID, username, err := authenticate(authCtx, sshUser, pubKey)
			if err != nil {
				return nil, err
			}
			return &ssh.Permissions{
				Extensions: map[string]string{
					"orchard_user_id":   fmt.Sprintf("%d", userID),
					"orchard_username":  strings.TrimSpace(username),
					"orchard_tenant_id": tenantID,
				},
			}, nil
		},
	}
	for _, signer := range signers {
		config.AddHostKey(signer)
	}

	return &SSHServer{
		config: config,
		backend: &orchardBackend{
			getStore:     getStore,
			db:           db,
			getRepo:      getRepo,
			indexLineage: indexLineage,
		},
		authenticate: authenticate,
		authorize:    authorize,
	}, nil
}

func (s *SSHServer) SetRefUpdateValidator(fn func(ctx context.Context, owner, repo string, repoID int64, refName string, oldHash, newHash object.Hash) error) {
	s.backend.validateRef = fn
}

func (s *SSHServer) SetPostRefUpdateHook(fn func(ctx context.Context, owner, repo string, repoID int64, refName string, newHash object.Hash)) {
	s.backend.postRefUpdate = fn
}

func (s *SSHServer) ListenAndServe(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.Serve(ln)
}

func (s *SSHServer) Serve(ln net.Listener) error {
	s.mu.Lock()
	s.listener = ln
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.listener = nil
		s.mu.Unlock()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go s.handleConn(conn)
	}
}

func (s *SSHServer) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return nil
	}
	return s.listener.Close()
}

const (
	sshHandshakeTimeout = 30 * time.Second
	sshIdleTimeout      = 5 * time.Minute
	sshTransferTimeout  = 30 * time.Minute
)

func (s *SSHServer) handleConn(conn net.Conn) {
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(sshHandshakeTimeout))
	sshConn, chans, reqs, err := ssh.NewServerConn(conn, s.config)
	if err != nil {
		return
	}
	// Bound authenticated sessions so idle or slow-loris SSH clients cannot pin
	// goroutines and file descriptors indefinitely.
	_ = conn.SetDeadline(time.Now().Add(sshTransferTimeout))
	defer sshConn.Close()

	go ssh.DiscardRequests(reqs)

	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "unsupported channel type")
			continue
		}
		ch, reqs, err := newChan.Accept()
		if err != nil {
			continue
		}
		go s.handleSession(sshConn, conn, ch, reqs)
	}
}

func (s *SSHServer) handleSession(conn *ssh.ServerConn, rawConn net.Conn, ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()

	idleTimer := time.NewTimer(sshIdleTimeout)
	defer idleTimer.Stop()

	for {
		select {
		case <-idleTimer.C:
			_ = rawConn.SetDeadline(time.Now())
			return
		case req, ok := <-reqs:
			if !ok {
				s.writeExit(ch, 0)
				return
			}
			switch req.Type {
			case "exec":
				idleTimer.Stop()
				var payload struct {
					Command string
				}
				if err := ssh.Unmarshal(req.Payload, &payload); err != nil {
					_ = req.Reply(false, nil)
					s.writeExit(ch, 255)
					return
				}
				_ = req.Reply(true, nil)
				status := s.runExec(conn, ch, payload.Command)
				s.writeExit(ch, status)
				return
			case "env":
				_ = req.Reply(true, nil)
			default:
				_ = req.Reply(false, nil)
			}
		}
	}
}

func (s *SSHServer) runExec(conn *ssh.ServerConn, ch ssh.Channel, command string) uint32 {
	claims, err := claimsFromSSHConn(conn)
	if err != nil {
		_, _ = io.WriteString(ch.Stderr(), "fatal: unauthorized\n")
		return 128
	}

	service, owner, repo, err := parseGitSSHCommand(command)
	if err != nil {
		_, _ = io.WriteString(ch.Stderr(), "fatal: "+err.Error()+"\n")
		return 128
	}

	write := service == "git-receive-pack"
	ctx := auth.SetClaims(context.Background(), claims)
	if conn != nil && conn.Permissions != nil {
		if tenantID := strings.TrimSpace(conn.Permissions.Extensions["orchard_tenant_id"]); tenantID != "" {
			ctx = database.WithTenantID(ctx, tenantID)
		}
	}
	if err := s.authorize(ctx, owner, repo, claims, write); err != nil {
		_, _ = io.WriteString(ch.Stderr(), "fatal: "+err.Error()+"\n")
		return 128
	}

	repoID := repoIDString(owner, repo)
	if err := s.backend.InfoRefs(ctx, repoID, service, ch); err != nil {
		_, _ = io.WriteString(ch.Stderr(), "fatal: "+err.Error()+"\n")
		return 128
	}

	switch service {
	case "git-upload-pack":
		if err := s.backend.UploadPack(withStatefulSSHContext(ctx), repoID, ch, ch); err != nil {
			_, _ = io.WriteString(ch.Stderr(), "fatal: "+err.Error()+"\n")
			return 1
		}
	case "git-receive-pack":
		if err := s.backend.ReceivePack(ctx, repoID, ch, ch); err != nil {
			_, _ = io.WriteString(ch.Stderr(), "fatal: "+err.Error()+"\n")
			return 1
		}
	default:
		_, _ = io.WriteString(ch.Stderr(), "fatal: unsupported git service\n")
		return 128
	}

	return 0
}

func (s *SSHServer) writeExit(ch ssh.Channel, status uint32) {
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct {
		Status uint32
	}{Status: status}))
}

func claimsFromSSHConn(conn *ssh.ServerConn) (*auth.Claims, error) {
	if conn == nil || conn.Permissions == nil {
		return nil, fmt.Errorf("missing SSH permissions")
	}
	userIDStr := strings.TrimSpace(conn.Permissions.Extensions["orchard_user_id"])
	username := strings.TrimSpace(conn.Permissions.Extensions["orchard_username"])
	if userIDStr == "" || username == "" {
		return nil, fmt.Errorf("missing SSH identity")
	}
	var userID int64
	if _, err := fmt.Sscanf(userIDStr, "%d", &userID); err != nil || userID <= 0 {
		return nil, fmt.Errorf("invalid SSH identity")
	}
	return &auth.Claims{UserID: userID, Username: username}, nil
}

func parseGitSSHCommand(command string) (service, owner, repo string, err error) {
	fields := strings.Fields(strings.TrimSpace(command))
	if len(fields) != 2 {
		return "", "", "", fmt.Errorf("unsupported SSH command")
	}

	service = strings.TrimSpace(fields[0])
	if service != "git-upload-pack" && service != "git-receive-pack" {
		return "", "", "", fmt.Errorf("unsupported SSH command")
	}

	rawPath := strings.TrimSpace(fields[1])
	rawPath = strings.Trim(rawPath, `"'`)
	rawPath = strings.TrimSpace(rawPath)
	rawPath = strings.TrimPrefix(rawPath, "/")
	rawPath = path.Clean("/" + rawPath)
	rawPath = strings.TrimPrefix(rawPath, "/")
	rawPath = strings.TrimSuffix(rawPath, ".git")

	parts := strings.Split(rawPath, "/")
	if len(parts) != 2 {
		return "", "", "", fmt.Errorf("repository path must be owner/repo.git")
	}
	owner = strings.TrimSpace(parts[0])
	repo = strings.TrimSpace(parts[1])
	if owner == "" || repo == "" || owner == "." || repo == "." {
		return "", "", "", fmt.Errorf("repository path must be owner/repo.git")
	}
	return service, owner, repo, nil
}
