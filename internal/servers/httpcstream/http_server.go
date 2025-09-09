package httpcstream

import (
    "bufio"
    "errors"
    "io"
    "net"
    "net/http"
    gopath "path"
    "strings"
    "time"

	"github.com/gin-gonic/gin"

	"github.com/bluenviron/mediamtx/internal/auth"
	"github.com/bluenviron/mediamtx/internal/conf"
	"github.com/bluenviron/mediamtx/internal/defs"
	"github.com/bluenviron/mediamtx/internal/logger"
	"github.com/bluenviron/mediamtx/internal/protocols/flv"
	"github.com/bluenviron/mediamtx/internal/protocols/httpp"
	"github.com/bluenviron/mediamtx/internal/protocols/mpegts"
)

type httpServer struct {
	address        string
	encryption     bool
	serverKey      string
	serverCert     string
	allowOrigin    string
	trustedProxies conf.IPNetworks
	readTimeout    conf.Duration
	allowed        map[string]bool
	pathManager    serverPathManager
	parent         *Server

	inner *httpp.Server
}

func (s *httpServer) initialize() error {
	router := gin.New()
	router.SetTrustedProxies(s.trustedProxies.ToTrustedProxies()) //nolint:errcheck

	router.Use(s.middlewareOrigin)
	router.Use(s.onRequest)

	s.inner = &httpp.Server{
		Address:     s.address,
		ReadTimeout: time.Duration(s.readTimeout),
		Encryption:  s.encryption,
		ServerCert:  s.serverCert,
		ServerKey:   s.serverKey,
		Handler:     router,
		Parent:      s,
	}
	if err := s.inner.Initialize(); err != nil {
		return err
	}
	return nil
}

// Log implements logger.Writer.
func (s *httpServer) Log(level logger.Level, format string, args ...interface{}) {
	s.parent.Log(level, format, args...)
}

func (s *httpServer) close() {
	s.inner.Close()
}

func (s *httpServer) middlewareOrigin(ctx *gin.Context) {
	ctx.Header("Access-Control-Allow-Origin", s.allowOrigin)
	ctx.Header("Access-Control-Allow-Credentials", "true")
	if ctx.Request.Method == http.MethodOptions && ctx.Request.Header.Get("Access-Control-Request-Method") != "" {
		ctx.Header("Access-Control-Allow-Methods", "OPTIONS, GET")
		ctx.Header("Access-Control-Allow-Headers", "Authorization, Range")
		ctx.AbortWithStatus(http.StatusNoContent)
		return
	}
}

// httpCStreamReader identifies an HTTP continuous-stream reader with the path manager.
type httpCStreamReader struct{ parent *Server }

func (r *httpCStreamReader) Close() {}
func (r *httpCStreamReader) APIReaderDescribe() defs.APIPathSourceOrReader {
	return defs.APIPathSourceOrReader{Type: "httpCStream", ID: ""}
}
func (r *httpCStreamReader) Log(level logger.Level, format string, args ...interface{}) {
	r.parent.Log(level, format, args...)
}

func (s *httpServer) onRequest(ctx *gin.Context) {
	if ctx.Request.Method != http.MethodGet {
		return
	}

	// path without leading '/'
	pa := strings.TrimPrefix(ctx.Request.URL.Path, "/")
	if pa == "" {
		ctx.Writer.WriteHeader(http.StatusNotFound)
		return
	}

	// determine target path and service
	service := "" // "ts" | "flv"
	streamPath := ""

	// support both "/<path>/stream.{ext}" and "/<path>.{ext}"
	base := gopath.Base(pa)
	switch {
	case strings.HasSuffix(pa, ".ts"):
		service = "ts"
		if base == "stream.ts" {
			streamPath = gopath.Dir(pa)
		} else {
			streamPath = strings.TrimSuffix(pa, ".ts")
		}
	case strings.HasSuffix(pa, ".flv"):
		service = "flv"
		if base == "stream.flv" {
			streamPath = gopath.Dir(pa)
		} else {
			streamPath = strings.TrimSuffix(pa, ".flv")
		}
	default:
		// only explicit endpoints are supported; no redirects
		ctx.Writer.WriteHeader(http.StatusNotFound)
		return
	}

	if service == "" || streamPath == "" {
		ctx.Writer.WriteHeader(http.StatusNotFound)
		return
	}

	streamPath = strings.TrimSuffix(streamPath, "/")

	// authenticate using the HTTP continuous streaming protocol
	_, err := s.pathManager.FindPathConf(defs.PathFindPathConfReq{
		AccessRequest: defs.PathAccessRequest{
			Name:        streamPath,
			Query:       ctx.Request.URL.RawQuery,
			Publish:     false,
			Proto:       auth.ProtocolHTTPCStream,
			Credentials: httpp.Credentials(ctx.Request),
			IP:          net.ParseIP(ctx.ClientIP()),
		},
	})
	if err != nil {
		var terr auth.Error
		if errors.As(err, &terr) {
			if terr.AskCredentials {
				ctx.Header("WWW-Authenticate", `Basic realm="mediamtx"`)
				ctx.Writer.WriteHeader(http.StatusUnauthorized)
				return
			}
			s.Log(logger.Info, "connection %v failed to authenticate: %v", httpp.RemoteAddr(ctx), terr.Message)
			<-time.After(auth.PauseAfterError)
			ctx.Writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		ctx.Writer.WriteHeader(http.StatusNotFound)
		return
	}

    // service gating
    if service == "ts" {
		if s.allowed != nil && !s.allowed["ts"] {
			ctx.Writer.WriteHeader(http.StatusNotFound)
			return
		}
		r := &httpCStreamReader{parent: s.parent}
		pa, str, err := s.pathManager.AddReader(defs.PathAddReaderReq{
			Author: r,
			AccessRequest: defs.PathAccessRequest{
				Name:     streamPath,
				Query:    ctx.Request.URL.RawQuery,
				Proto:    auth.ProtocolHTTPCStream,
				SkipAuth: true,
			},
		})
		if err != nil {
			ctx.Writer.WriteHeader(http.StatusNotFound)
			return
		}
		defer pa.RemoveReader(defs.PathRemoveReaderReq{Author: r})
		defer str.RemoveReader(r)

        // register connection for API visibility
        c := newConn(httpp.RemoteAddr(ctx), streamPath, ctx.Request.URL.RawQuery)
        s.parent.addConn(c)
        defer s.parent.removeConn(c)

        ctx.Header("Content-Type", "video/MP2T")
        ctx.Header("Cache-Control", "no-cache")
        ctx.Status(http.StatusOK)

        // wrap the underlying writer to count bytes
        crw := &countingResponseWriter{w: ctx.Writer, c: c}
        bw := bufio.NewWriterSize(crw, 64*1024)

        _ = mpegts.FromStream(str, r, bw, nil, 0)

        str.StartReader(r)
        select {
        case <-ctx.Request.Context().Done():
            return
        case <-c.done:
            return
        case err = <-str.ReaderError(r):
            _ = err
            return
        }

	} else if service == "flv" {
		if s.allowed != nil && !s.allowed["flv"] {
			ctx.Writer.WriteHeader(http.StatusNotFound)
			return
		}

		r := &httpCStreamReader{parent: s.parent}
		pa, str, err := s.pathManager.AddReader(defs.PathAddReaderReq{
			Author: r,
			AccessRequest: defs.PathAccessRequest{
				Name:     streamPath,
				Query:    ctx.Request.URL.RawQuery,
				Proto:    auth.ProtocolHTTPCStream,
				SkipAuth: true,
			},
		})
		if err != nil {
			ctx.Writer.WriteHeader(http.StatusNotFound)
			return
		}
		defer pa.RemoveReader(defs.PathRemoveReaderReq{Author: r})
		defer str.RemoveReader(r)

        // register connection for API visibility
        c := newConn(httpp.RemoteAddr(ctx), streamPath, ctx.Request.URL.RawQuery)
        s.parent.addConn(c)
        defer s.parent.removeConn(c)

        ctx.Header("Content-Type", "video/x-flv")
        ctx.Header("Cache-Control", "no-cache")
        ctx.Status(http.StatusOK)

        // wrap the underlying writer to count bytes
        crw := &countingResponseWriter{w: ctx.Writer, c: c}
        bw := bufio.NewWriterSize(crw, 64*1024)

        _ = flv.FromStream(str, r, bw, nil, 0)

        str.StartReader(r)
        select {
        case <-ctx.Request.Context().Done():
            return
        case <-c.done:
            return
        case err = <-str.ReaderError(r):
            _ = err
            return
        }

	}

	// Not a known endpoint
	ctx.Writer.WriteHeader(http.StatusNotFound)
}

// countingResponseWriter wraps an io.Writer and counts bytes written.
type countingResponseWriter struct {
    w io.Writer
    c *conn
}

func (cw *countingResponseWriter) Write(p []byte) (int, error) {
    n, err := cw.w.Write(p)
    if n > 0 {
        cw.c.mutex.Lock()
        cw.c.bytesSent += uint64(n)
        cw.c.mutex.Unlock()
    }
    return n, err
}
