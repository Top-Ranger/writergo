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
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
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
		log.Println(w.Key, "can not read initial state:", err)
	}
	w.connections = make(map[string]*websocket.Conn)
	w.ctx, w.cancel = context.WithCancel(context.Background())
	go w.backupWorker()
	return nil
}

func (w *writer) AddNew(conn *websocket.Conn) error {
	w.l.Lock()
	defer w.l.Unlock()

	key := strconv.Itoa(w.counter)
	w.counter++

	w.currentL.Lock()
	current := w.current
	w.currentL.Unlock()
	c := command{Comm: commandInitialSend, Data: current}
	err := conn.WriteJSON(&c)
	if err != nil {
		if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
			log.Println(w.Key, key, "send initial state:", err)
		}
		return err
	}

	go writerWorker(conn, key, w)

	w.connections[key] = conn

	log.Println(w.Key, "added:", key)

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
				log.Println(w.Key, "close:", err)
			}
		}
		delete(w.connections, key)

		log.Println(w.Key, "removed:", key)

		w.push(command{Comm: commandNumberUser, Data: strconv.Itoa(len(w.connections))}, "")
	}()
}

func (w *writer) CanBeDeleted() bool {
	w.l.Lock()
	defer w.l.Unlock()

	return len(w.connections) == 0
}

func (w *writer) Delete() error {
	// Ask connected clients for their current state, so the saved
	// document is up to date even if the backup tick did not run yet.
	w.push(command{Comm: commandSnapshotRequest}, "")
	time.Sleep(time.Duration(config.SyncSeconds) * time.Second)

	w.cancel()

	w.currentL.Lock()
	current := w.current
	w.currentL.Unlock()

	log.Println(w.Key, "done")

	return ds.SaveWriter(w.Key, current)
}

func (w *writer) push(data command, sender string) {
	go func() {
		w.l.Lock()
		defer w.l.Unlock()
		for k := range w.connections {
			if k != sender {
				err := w.connections[k].WriteJSON(&data)
				if err != nil {
					if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
						log.Println(w.Key, k, "write command:", err)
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
				log.Println(w.Key, key, "socket error:", err)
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
			w.currentL.Lock()
			w.current = c.Data
			w.currentL.Unlock()
			err := ds.SaveWriter(w.Key, c.Data)
			if err != nil {
				log.Println(w.Key, "can not save snapshot:", err)
			}
		default:
			log.Println(w.Key, key, "unknown control:", c.Comm)
		}
	}
}

func (w *writer) backupWorker() {
	t := time.NewTicker(time.Duration(config.GCMinutes) * time.Minute)
	for {
		select {
		case <-t.C:
			log.Println(w.Key, "starting backup")
			w.l.Lock()
			empty := len(w.connections) == 0
			w.l.Unlock()
			if empty {
				w.currentL.Lock()
				current := w.current
				w.currentL.Unlock()
				err := ds.SaveWriter(w.Key, current)
				if err != nil {
					log.Println(w.Key, "can not backup data:", err)
				}
			} else {
				// Ask the clients for the current document state; the reply
				// is stored via the snapshot handler in writerWorker.
				w.push(command{Comm: commandSnapshotRequest}, "")
			}
		case <-w.ctx.Done():
			t.Stop()
			return
		}
	}
}
