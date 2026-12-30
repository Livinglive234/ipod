package main

// Link to EscaPi's glue service (JSON lines over a Unix socket; glue is the server).
//
// glue -> client: {"t":"track","title","artist","album","duration_ms","position_ms","playing"}
// client -> glue: {"t":"hello","v":1}, {"t":"key","key":"play|pause|toggle|next|prev"},
//                 {"t":"sync","playing":bool}
//
// The track is what SYNC shows and asks for; SYNC's play controls go to glue as keys.

import (
	"bufio"
	"encoding/json"
	"net"
	"sync"
	"time"

	extremote "github.com/oandrew/ipod/lingo-extremote"
)

type glueTrack struct {
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	DurationMs uint32 `json:"duration_ms"`
	PositionMs uint32 `json:"position_ms"`
	Playing    bool   `json:"playing"`
}

// How long glue may take to accept a line. It's written from the iPod protocol handler, so a
// stalled glue mustn't hold SYNC up for longer.
const glueWriteTimeout = time.Second

type GlueLink struct {
	path string

	mu    sync.Mutex
	conn  net.Conn
	track glueTrack
	at    time.Time // when position_ms was last set, to advance it while playing
}

func NewGlueLink(path string) *GlueLink {
	g := &GlueLink{path: path, track: glueTrack{Title: "EscaPi"}, at: time.Now()}
	go g.run()
	return g
}

func (g *GlueLink) run() {
	for {
		conn, err := net.Dial("unix", g.path)
		if err != nil {
			time.Sleep(time.Second)
			continue
		}
		log.WithField("path", g.path).Info("glue connected")
		g.mu.Lock()
		g.conn = conn
		g.mu.Unlock()
		g.send(map[string]interface{}{"t": "hello", "v": 1})

		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			var msg struct {
				T string `json:"t"`
				glueTrack
			}
			if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.T != "track" {
				continue
			}
			g.mu.Lock()
			g.track = msg.glueTrack
			g.at = time.Now()
			g.mu.Unlock()
			log.WithField("title", msg.Title).WithField("artist", msg.Artist).
				WithField("playing", msg.Playing).Debug("glue track")
		}
		g.mu.Lock()
		g.conn = nil
		g.mu.Unlock()
		conn.Close()
		log.Warn("glue disconnected")
		time.Sleep(time.Second)
	}
}

func (g *GlueLink) send(msg interface{}) {
	b, err := json.Marshal(msg)
	if err != nil {
		return
	}
	g.mu.Lock()
	conn := g.conn
	g.mu.Unlock()
	if conn == nil {
		return
	}
	err = conn.SetWriteDeadline(time.Now().Add(glueWriteTimeout))
	if err == nil {
		_, err = conn.Write(append(b, '\n'))
	}
	if err != nil {
		log.WithError(err).Warn("glue write failed, reconnecting")
		g.mu.Lock()
		if g.conn == conn {
			g.conn = nil // later sends don't wait on it too
		}
		g.mu.Unlock()
		conn.Close() // ends run's read loop, which connects again
	}
}

// --- extremote.DeviceExtRemote ---

func (g *GlueLink) PlaybackStatus() (trackLength, trackPos uint32, state extremote.PlayerState) {
	g.mu.Lock()
	defer g.mu.Unlock()
	pos := g.track.PositionMs
	state = extremote.PlayerStatePaused
	if g.track.Playing {
		state = extremote.PlayerStatePlaying
		pos += uint32(time.Since(g.at) / time.Millisecond)
	}
	length := g.track.DurationMs
	if length == 0 {
		length = 3600 * 1000 // unknown: an hour-long track, so SYNC never sees it end
	}
	if pos > length {
		pos = length
	}
	return length, pos, state
}

func (g *GlueLink) TrackInfo() (title, artist, album string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	title = g.track.Title
	if title == "" {
		title = "EscaPi"
	}
	return title, g.track.Artist, g.track.Album
}

func (g *GlueLink) PlayControl(cmd extremote.PlayControlCmd) {
	key := ""
	switch cmd {
	case extremote.PlayControlToggle:
		key = "toggle"
	case extremote.PlayControlPlay:
		key = "play"
	case extremote.PlayControlPause, extremote.PlayControlStop:
		key = "pause"
	case extremote.PlayControlNextTrack, extremote.PlayControlNext:
		key = "next"
	case extremote.PlayControlPrevTrack, extremote.PlayControlPrev:
		key = "prev"
	}
	if key != "" {
		g.send(map[string]interface{}{"t": "key", "key": key})
	}
}
