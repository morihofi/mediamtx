// Package httpcstream provides a progressive HTTP transport server (e.g., MPEG-TS).
package httpcstream

import (
    "context"
    "sync"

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
    Address        string
    Encryption     bool
    ServerKey      string
    ServerCert     string
    AllowOrigin    string
    TrustedProxies conf.IPNetworks
    ReadTimeout    conf.Duration
    PathManager    serverPathManager
    Parent         logger.Writer

    ctx       context.Context
    ctxCancel func()
    wg        sync.WaitGroup

    http *httpServer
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
        pathManager:    s.PathManager,
        parent:         s,
    }
    if err := s.http.initialize(); err != nil {
        cancel()
        return err
    }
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

