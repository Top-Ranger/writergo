// SPDX-License-Identifier: Apache-2.0
// Copyright 2020,2022 Marcus Soll
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	  http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"context"
	"errors"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// maxConnectionsPerWriter bounds how many clients may be attached to a single
// document at once. It is generous enough for normal collaborative use.
const maxConnectionsPerWriter = 100

const (
	writeWait = 10 * time.Second
	pongWait  = 60 * time.Second
	// pingPeriod must be shorter than pongWait
	pingPeriod = 45 * time.Second
)

const (
	commandInitialSend     = "state"
	commandNumberUser      = "number_user"
	commandSyncStep1       = "sync_step1"
	commandSyncStep2       = "sync_step2"
	commandUpdate          = "update"
	commandSnapshotRequest = "snapshot_request"
	commandSnapshot        = "snapshot"
)

type writer struct {
	Key string

	l           sync.Mutex
	connections map[string]*websocket.Conn
	counter     int
	ctx         context.Context
	cancel      context.CancelFunc

	currentL sync.Mutex
	current  string
}

type command struct {
	Comm string
	Data string
}

func (w *writer) Init() error {
	var err error
	w.current, err = ds.LoadWriter(w.Key)
	if err != nil {
		log.Println(strconv.Quote(w.Key), "can not read initial state:", err)
	}
	w.connections = make(map[string]*websocket.Conn)
	w.ctx, w.cancel = context.WithCancel(context.Background())
	go w.backupWorker()
	return nil
}

func (w *writer) AddNew(conn *websocket.Conn) error {
	w.l.Lock()
	defer w.l.Unlock()

	if w.ctx.Err() != nil {
		conn.Close()
		return errors.New("writer already deleted")
	}

	if len(w.connections) >= maxConnectionsPerWriter {
		conn.Close()
		return errors.New("too many connections for this document")
	}

	key := strconv.Itoa(w.counter)
	w.counter++

	conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	w.currentL.Lock()
	current := w.current
	w.currentL.Unlock()
	c := command{Comm: commandInitialSend, Data: current}
	err := writeCommand(conn, &c)
	if err != nil {
		if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
			log.Println(strconv.Quote(w.Key), key, "send initial state:", err)
		}
		return err
	}

	go writerWorker(conn, key, w)
	go w.pingWorker(conn, key)

	w.connections[key] = conn

	log.Println(strconv.Quote(w.Key), "added:", key)

	w.push(command{Comm: commandNumberUser, Data: strconv.Itoa(len(w.connections))}, "")

	return nil
}

func (w *writer) Remove(key string) {
	go func() {
		w.l.Lock()
		defer w.l.Unlock()

		conn := w.connections[key]
		if conn != nil {
			if err := conn.Close(); err != nil {
				log.Println(strconv.Quote(w.Key), "close:", err)
			}
		}
		delete(w.connections, key)

		log.Println(strconv.Quote(w.Key), "removed:", key)

		w.push(command{Comm: commandNumberUser, Data: strconv.Itoa(len(w.connections))}, "")
	}()
}

func (w *writer) CanBeDeleted() bool {
	w.l.Lock()
	defer w.l.Unlock()

	return len(w.connections) == 0
}

// saveCurrent asks the connected clients for their current state and
// stores it via the data safe. Clients also send snapshots periodically,
// so w.current is usually up to date even if no client is connected.
func (w *writer) saveCurrent() error {
	w.push(command{Comm: commandSnapshotRequest}, "")
	time.Sleep(time.Duration(config.SyncSeconds) * time.Second)

	w.currentL.Lock()
	current := w.current
	w.currentL.Unlock()

	return ds.SaveWriter(w.Key, current)
}

func (w *writer) Delete() error {
	err := w.saveCurrent()

	w.cancel()

	log.Println(strconv.Quote(w.Key), "done")

	return err
}

func writeCommand(conn *websocket.Conn, c *command) error {
	conn.SetWriteDeadline(time.Now().Add(writeWait))
	return conn.WriteJSON(c)
}

// pingWorker keeps the connection alive and reaps clients that silently
// vanished. Writes are serialized through w.l like all other writes.
func (w *writer) pingWorker(conn *websocket.Conn, key string) {
	t := time.NewTicker(pingPeriod)
	defer t.Stop()
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-t.C:
			w.l.Lock()
			conn.SetWriteDeadline(time.Now().Add(writeWait))
			err := conn.WriteMessage(websocket.PingMessage, nil)
			w.l.Unlock()
			if err != nil {
				w.Remove(key)
				return
			}
		}
	}
}

func (w *writer) push(data command, sender string) {
	go func() {
		w.l.Lock()
		defer w.l.Unlock()
		for k := range w.connections {
			if k != sender {
				err := writeCommand(w.connections[k], &data)
				if err != nil {
					if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
						log.Println(strconv.Quote(w.Key), k, "write command:", err)
					}
					w.Remove(k)
				}
			}
		}
	}()
}

func writerWorker(conn *websocket.Conn, key string, w *writer) {
	for {
		time.Sleep(10 * time.Millisecond)
		var c command
		err := conn.ReadJSON(&c)
		if err != nil {
			// Stop on error - something went wrong
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				log.Println(strconv.Quote(w.Key), key, "socket error:", err)
			}
			w.Remove(key)
			return
		}
		switch c.Comm {
		case commandSyncStep1, commandSyncStep2, commandUpdate:
			// Relay CRDT sync messages to all other clients.
			// Yjs updates are idempotent, so broadcasting them is safe.
			w.push(c, key)
		case commandSnapshot:
			// Keep the in-memory state current; it is written to the
			// data safe on the backup tick and on Delete.
			w.currentL.Lock()
			w.current = c.Data
			w.currentL.Unlock()
		default:
			log.Println(strconv.Quote(w.Key), key, "unknown control:", c.Comm)
		}
	}
}

func (w *writer) backupWorker() {
	if config.GCMinutes <= 0 {
		// No periodic backup; the state is still saved on Delete.
		<-w.ctx.Done()
		return
	}
	t := time.NewTicker(time.Duration(config.GCMinutes) * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			log.Println(strconv.Quote(w.Key), "starting backup")
			if err := w.saveCurrent(); err != nil {
				log.Println(strconv.Quote(w.Key), "can not backup data:", err)
			}
		case <-w.ctx.Done():
			t.Stop()
			return
		}
	}
}
