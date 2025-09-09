// Package httpcstream provides a progressive HTTP transport server (e.g., MPEG-TS).
package httpcstream

import (
    "context"
    "fmt"
    "sync"

    "github.com/google/uuid"

    "github.com/bluenviron/mediamtx/internal/conf"
    "github.com/bluenviron/mediamtx/internal/defs"
    "github.com/bluenviron/mediamtx/internal/logger"
    "github.com/bluenviron/mediamtx/internal/stream"
)

type serverPathManager interface {
	FindPathConf(req defs.PathFindPathConfReq) (*conf.Path, error)
	AddReader(req defs.PathAddReaderReq) (defs.Path, *stream.Stream, error)
}

// Server is the progressive HTTP transport server.
type Server struct {
	Address         string
	Encryption      bool
	ServerKey       string
	ServerCert      string
	AllowOrigin     string
	TrustedProxies  conf.IPNetworks
	ReadTimeout     conf.Duration
	AllowedServices map[string]bool
	PathManager     serverPathManager
	Parent          logger.Writer

	ctx       context.Context
	ctxCancel func()
	wg        sync.WaitGroup

    http *httpServer

    // connections tracking
    mutex sync.RWMutex
    conns map[*conn]struct{}
}

// Initialize starts the server.
func (s *Server) Initialize() error {
	ctx, cancel := context.WithCancel(context.Background())
	s.ctx, s.ctxCancel = ctx, cancel

	s.http = &httpServer{
		address:        s.Address,
		encryption:     s.Encryption,
		serverKey:      s.ServerKey,
		serverCert:     s.ServerCert,
		allowOrigin:    s.AllowOrigin,
		trustedProxies: s.TrustedProxies,
		readTimeout:    s.ReadTimeout,
		allowed:        s.AllowedServices,
		pathManager:    s.PathManager,
		parent:         s,
	}
    if err := s.http.initialize(); err != nil {
        cancel()
        return err
    }
    s.conns = make(map[*conn]struct{})
    s.Log(logger.Info, "listener opened on "+s.Address)
    return nil
}

// Log implements logger.Writer.
func (s *Server) Log(level logger.Level, format string, args ...interface{}) {
	s.Parent.Log(level, "[HTTP-CSTREAM] "+format, args...)
}

// Close shuts down the server.
func (s *Server) Close() {
	s.Log(logger.Info, "listener is closing")
	s.ctxCancel()
    if s.http != nil {
        s.http.close()
    }
}

// addConn registers a connection.
func (s *Server) addConn(c *conn) {
    s.mutex.Lock()
    s.conns[c] = struct{}{}
    s.mutex.Unlock()
}

// removeConn unregisters a connection.
func (s *Server) removeConn(c *conn) {
    s.mutex.Lock()
    delete(s.conns, c)
    s.mutex.Unlock()
}

// findConnByUUID finds a connection by UUID.
func (s *Server) findConnByUUID(id uuid.UUID) *conn {
    s.mutex.RLock()
    defer s.mutex.RUnlock()
    for c := range s.conns {
        if c.uuid == id {
            return c
        }
    }
    return nil
}

// ErrConnNotFound is returned when a connection is not found.
var ErrConnNotFound = fmt.Errorf("connection not found")

// APIConnsList is called by api.
func (s *Server) APIConnsList() (*defs.APIHTTPCStreamConnList, error) {
    s.mutex.RLock()
    defer s.mutex.RUnlock()
    data := &defs.APIHTTPCStreamConnList{Items: []*defs.APIHTTPCStreamConn{}}
    for c := range s.conns {
        data.Items = append(data.Items, c.apiItem())
    }
    return data, nil
}

// APIConnsGet is called by api.
func (s *Server) APIConnsGet(id uuid.UUID) (*defs.APIHTTPCStreamConn, error) {
    c := s.findConnByUUID(id)
    if c == nil {
        return nil, ErrConnNotFound
    }
    return c.apiItem(), nil
}

// APIConnsKick is called by api.
func (s *Server) APIConnsKick(id uuid.UUID) error {
    c := s.findConnByUUID(id)
    if c == nil {
        return ErrConnNotFound
    }
    // remove first to avoid re-entrancy issues
    s.removeConn(c)
    c.Close()
    return nil
}
