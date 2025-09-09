package httpcstream

import (
    "sync"
    "time"

    "github.com/google/uuid"

    "github.com/bluenviron/mediamtx/internal/defs"
)

// conn represents a single HTTP continuous streaming connection.
type conn struct {
    uuid        uuid.UUID
    created     time.Time
    remoteAddr  string
    pathName    string
    query       string

    // updated from the streaming goroutine only
    bytesSent uint64

    // closed to force termination from API (kick)
    done chan struct{}

    // mutex protects read access to fields
    mutex sync.RWMutex
}

func newConn(remoteAddr, pathName, query string) *conn {
    return &conn{
        uuid:       uuid.New(),
        created:    time.Now(),
        remoteAddr: remoteAddr,
        pathName:   pathName,
        query:      query,
        done:       make(chan struct{}),
    }
}

func (c *conn) Close() {
    // best-effort close
    select {
    case <-c.done:
    default:
        close(c.done)
    }
}

func (c *conn) apiItem() *defs.APIHTTPCStreamConn {
    c.mutex.RLock()
    defer c.mutex.RUnlock()

    return &defs.APIHTTPCStreamConn{
        ID:         c.uuid,
        Created:    c.created,
        RemoteAddr: c.remoteAddr,
        State:      defs.APIHTTPCStreamConnStateRead,
        Path:       c.pathName,
        Query:      c.query,
        BytesSent:  c.bytesSent,
    }
}

