package httpcstream

import (
    "net/http"
    "net"
    "testing"
    "time"

    "github.com/bluenviron/gortsplib/v4/pkg/description"
    "github.com/stretchr/testify/require"

    "github.com/bluenviron/mediamtx/internal/auth"
    "github.com/bluenviron/mediamtx/internal/conf"
    "github.com/bluenviron/mediamtx/internal/defs"
    "github.com/bluenviron/mediamtx/internal/externalcmd"
    "github.com/bluenviron/mediamtx/internal/stream"
    "github.com/bluenviron/mediamtx/internal/test"
)

type dummyPathManager struct {
    findPathConfImpl func(req defs.PathFindPathConfReq) (*conf.Path, error)
    addReaderImpl    func(req defs.PathAddReaderReq) (defs.Path, *stream.Stream, error)
}

func (pm *dummyPathManager) FindPathConf(req defs.PathFindPathConfReq) (*conf.Path, error) {
    if pm.findPathConfImpl != nil {
        return pm.findPathConfImpl(req)
    }
    return &conf.Path{}, nil
}

func (pm *dummyPathManager) AddReader(req defs.PathAddReaderReq) (defs.Path, *stream.Stream, error) {
    return pm.addReaderImpl(req)
}

type dummyPath struct{}

func (pa *dummyPath) Name() string { return "teststream" }
func (pa *dummyPath) SafeConf() *conf.Path { return &conf.Path{} }
func (pa *dummyPath) ExternalCmdEnv() externalcmd.Environment { return nil }
func (pa *dummyPath) RemovePublisher(_ defs.PathRemovePublisherReq) {}
func (pa *dummyPath) RemoveReader(_ defs.PathRemoveReaderReq) {}

func TestHTTPFLVGating(t *testing.T) {
    s := &Server{
        Address:         "127.0.0.1:8892",
        Encryption:      false,
        ServerKey:       "",
        ServerCert:      "",
        AllowOrigin:     "*",
        TrustedProxies:  conf.IPNetworks{},
        ReadTimeout:     conf.Duration(10 * time.Second),
        AllowedServices: map[string]bool{"ts": true},
        PathManager:     &dummyPathManager{},
        Parent:          test.NilLogger,
    }
    err := s.Initialize()
    require.NoError(t, err)
    defer s.Close()

    tr := &http.Transport{}
    defer tr.CloseIdleConnections()
    hc := &http.Client{Transport: tr, Timeout: 3 * time.Second}

    req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:8892/test/stream.flv", nil)
    require.NoError(t, err)

    res, err := hc.Do(req)
    require.NoError(t, err)
    defer res.Body.Close()

    require.Equal(t, http.StatusNotFound, res.StatusCode)
}

func TestHTTPFLVStatus(t *testing.T) {
    desc := &description.Session{Medias: []*description.Media{test.MediaH264, test.MediaMPEG4Audio}}
    strm := &stream.Stream{
        WriteQueueSize:     512,
        RTPMaxPayloadSize:  1450,
        Desc:               desc,
        GenerateRTPPackets: true,
        Parent:             test.NilLogger,
    }
    err := strm.Initialize()
    require.NoError(t, err)

    pm := &dummyPathManager{
        findPathConfImpl: func(req defs.PathFindPathConfReq) (*conf.Path, error) {
            require.Equal(t, auth.ProtocolHTTPCStream, req.AccessRequest.Proto)
            return &conf.Path{}, nil
        },
        addReaderImpl: func(req defs.PathAddReaderReq) (defs.Path, *stream.Stream, error) {
            require.True(t, req.AccessRequest.SkipAuth)
            return &dummyPath{}, strm, nil
        },
    }

    ln, err := net.Listen("tcp", "127.0.0.1:0")
    require.NoError(t, err)
    addr := ln.Addr().String()
    ln.Close()

    s := &Server{
        Address:         addr,
        Encryption:      false,
        ServerKey:       "",
        ServerCert:      "",
        AllowOrigin:     "*",
        TrustedProxies:  conf.IPNetworks{},
        ReadTimeout:     conf.Duration(10 * time.Second),
        AllowedServices: map[string]bool{"flv": true},
        PathManager:     pm,
        Parent:          test.NilLogger,
    }
    err = s.Initialize()
    require.NoError(t, err)
    defer s.Close()

    tr := &http.Transport{}
    defer tr.CloseIdleConnections()
    hc := &http.Client{Transport: tr}

    req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/teststream/stream.flv", nil)
    require.NoError(t, err)

    res, err := hc.Do(req)
    require.NoError(t, err)
    defer res.Body.Close()
    require.Equal(t, http.StatusOK, res.StatusCode)

    // validate content type
    require.Equal(t, "video/x-flv", res.Header.Get("Content-Type"))
}

func TestHTTPFLVStatusPathWithExt(t *testing.T) {
    desc := &description.Session{Medias: []*description.Media{test.MediaH264, test.MediaMPEG4Audio}}
    strm := &stream.Stream{
        WriteQueueSize:     512,
        RTPMaxPayloadSize:  1450,
        Desc:               desc,
        GenerateRTPPackets: true,
        Parent:             test.NilLogger,
    }
    err := strm.Initialize()
    require.NoError(t, err)

    pm := &dummyPathManager{
        findPathConfImpl: func(req defs.PathFindPathConfReq) (*conf.Path, error) {
            require.Equal(t, auth.ProtocolHTTPCStream, req.AccessRequest.Proto)
            return &conf.Path{}, nil
        },
        addReaderImpl: func(req defs.PathAddReaderReq) (defs.Path, *stream.Stream, error) {
            require.True(t, req.AccessRequest.SkipAuth)
            return &dummyPath{}, strm, nil
        },
    }

    ln, err := net.Listen("tcp", "127.0.0.1:0")
    require.NoError(t, err)
    addr := ln.Addr().String()
    ln.Close()

    s := &Server{
        Address:         addr,
        Encryption:      false,
        ServerKey:       "",
        ServerCert:      "",
        AllowOrigin:     "*",
        TrustedProxies:  conf.IPNetworks{},
        ReadTimeout:     conf.Duration(10 * time.Second),
        AllowedServices: map[string]bool{"flv": true},
        PathManager:     pm,
        Parent:          test.NilLogger,
    }
    err = s.Initialize()
    require.NoError(t, err)
    defer s.Close()

    tr := &http.Transport{}
    defer tr.CloseIdleConnections()
    hc := &http.Client{Transport: tr}

    req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/teststream.flv", nil)
    require.NoError(t, err)

    res, err := hc.Do(req)
    require.NoError(t, err)
    defer res.Body.Close()
    require.Equal(t, http.StatusOK, res.StatusCode)

    // validate content type
    require.Equal(t, "video/x-flv", res.Header.Get("Content-Type"))
}

func TestHTTPTSStatusPathWithExt(t *testing.T) {
    desc := &description.Session{Medias: []*description.Media{test.MediaH264, test.MediaMPEG4Audio}}
    strm := &stream.Stream{
        WriteQueueSize:     512,
        RTPMaxPayloadSize:  1450,
        Desc:               desc,
        GenerateRTPPackets: true,
        Parent:             test.NilLogger,
    }
    err := strm.Initialize()
    require.NoError(t, err)

    pm := &dummyPathManager{
        findPathConfImpl: func(req defs.PathFindPathConfReq) (*conf.Path, error) {
            require.Equal(t, auth.ProtocolHTTPCStream, req.AccessRequest.Proto)
            return &conf.Path{}, nil
        },
        addReaderImpl: func(req defs.PathAddReaderReq) (defs.Path, *stream.Stream, error) {
            require.True(t, req.AccessRequest.SkipAuth)
            return &dummyPath{}, strm, nil
        },
    }

    ln, err := net.Listen("tcp", "127.0.0.1:0")
    require.NoError(t, err)
    addr := ln.Addr().String()
    ln.Close()

    s := &Server{
        Address:         addr,
        Encryption:      false,
        ServerKey:       "",
        ServerCert:      "",
        AllowOrigin:     "*",
        TrustedProxies:  conf.IPNetworks{},
        ReadTimeout:     conf.Duration(10 * time.Second),
        AllowedServices: map[string]bool{"ts": true},
        PathManager:     pm,
        Parent:          test.NilLogger,
    }
    err = s.Initialize()
    require.NoError(t, err)
    defer s.Close()

    tr := &http.Transport{}
    defer tr.CloseIdleConnections()
    hc := &http.Client{Transport: tr}

    req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/teststream.ts", nil)
    require.NoError(t, err)

    res, err := hc.Do(req)
    require.NoError(t, err)
    defer res.Body.Close()
    require.Equal(t, http.StatusOK, res.StatusCode)

    // validate content type
    require.Equal(t, "video/MP2T", res.Header.Get("Content-Type"))
}
