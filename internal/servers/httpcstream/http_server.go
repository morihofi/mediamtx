package httpcstream

import (
	"bufio"
	"errors"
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
	streamTS := false
	streamFLV := false
	dir := pa
	fname := ""

	if strings.HasSuffix(pa, "/stream.mpegts") {
		dir = gopath.Dir(pa)
		streamTS = true
	} else if strings.HasSuffix(pa, ".mpegts") {
		dir = strings.TrimSuffix(pa, ".mpegts")
		streamTS = true
	} else if strings.HasSuffix(pa, ".ts") {
		dir = strings.TrimSuffix(pa, ".ts")
		streamTS = true
	} else if strings.HasSuffix(pa, "/stream.flv") {
		dir = gopath.Dir(pa)
		streamFLV = true
	} else if strings.HasSuffix(pa, ".flv") {
		dir = strings.TrimSuffix(pa, ".flv")
		streamFLV = true
	} else if strings.Contains(pa, "/") {
		dir, fname = gopath.Dir(pa), gopath.Base(pa)
	} else {
		// single segment like 'mystream' -> redirect to stream.mpegts
		ctx.Redirect(http.StatusFound, "/"+pa+"/stream.mpegts"+func() string {
			if q := ctx.Request.URL.RawQuery; q != "" {
				return "?" + q
			}
			return ""
		}())
		return
	}

	dir = strings.TrimSuffix(dir, "/")
	if dir == "" {
		ctx.Writer.WriteHeader(http.StatusNotFound)
		return
	}

	// auth like HLS
	_, err := s.pathManager.FindPathConf(defs.PathFindPathConfReq{
		AccessRequest: defs.PathAccessRequest{
			Name:        dir,
			Query:       ctx.Request.URL.RawQuery,
			Publish:     false,
			Proto:       auth.ProtocolHLS,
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
			s.parent.Log(logger.Info, "connection %v failed to authenticate: %v", httpp.RemoteAddr(ctx), terr.Message)
			<-time.After(auth.PauseAfterError)
			ctx.Writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		ctx.Writer.WriteHeader(http.StatusNotFound)
		return
	}

	// service gating
	if streamTS || fname == "stream.mpegts" {
		if s.allowed != nil && !s.allowed["ts"] {
			ctx.Writer.WriteHeader(http.StatusNotFound)
			return
		}
		r := &httpCStreamReader{parent: s.parent}
		pa, str, err := s.pathManager.AddReader(defs.PathAddReaderReq{
			Author: r,
			AccessRequest: defs.PathAccessRequest{
				Name:     dir,
				Query:    ctx.Request.URL.RawQuery,
				Proto:    auth.ProtocolHLS,
				SkipAuth: true,
			},
		})
		if err != nil {
			ctx.Writer.WriteHeader(http.StatusNotFound)
			return
		}
		defer pa.RemoveReader(defs.PathRemoveReaderReq{Author: r})
		defer str.RemoveReader(r)

		ctx.Header("Content-Type", "video/MP2T")
		ctx.Header("Cache-Control", "no-cache")
		ctx.Status(http.StatusOK)

		bw := bufio.NewWriterSize(ctx.Writer, 64*1024)
		_ = mpegts.FromStream(str, r, bw, nil, 0)

		str.StartReader(r)
		select {
		case <-ctx.Request.Context().Done():
			return
		case err = <-str.ReaderError(r):
			_ = err
			return
		}

	} else if streamFLV || fname == "stream.flv" {
		if s.allowed != nil && !s.allowed["flv"] {
			ctx.Writer.WriteHeader(http.StatusNotFound)
			return
		}

		r := &httpCStreamReader{parent: s.parent}
		pa, str, err := s.pathManager.AddReader(defs.PathAddReaderReq{
			Author: r,
			AccessRequest: defs.PathAccessRequest{
				Name:     dir,
				Query:    ctx.Request.URL.RawQuery,
				Proto:    auth.ProtocolHLS,
				SkipAuth: true,
			},
		})
		if err != nil {
			ctx.Writer.WriteHeader(http.StatusNotFound)
			return
		}
		defer pa.RemoveReader(defs.PathRemoveReaderReq{Author: r})
		defer str.RemoveReader(r)

		ctx.Header("Content-Type", "video/x-flv")
		ctx.Header("Cache-Control", "no-cache")
		ctx.Status(http.StatusOK)

		bw := bufio.NewWriterSize(ctx.Writer, 64*1024)
		_ = flv.FromStream(str, r, bw, nil, 0)

		str.StartReader(r)
		select {
		case <-ctx.Request.Context().Done():
			return
		case err = <-str.ReaderError(r):
			_ = err
			return
		}
		return
	}

	// Not a known endpoint
	ctx.Writer.WriteHeader(http.StatusNotFound)
}
