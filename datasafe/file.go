// SPDX-License-Identifier: Apache-2.0
// Copyright 2022 Marcus Soll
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

package datasafe

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Top-Ranger/writergo/registry"
)

func init() {
	err := registry.RegisterDataSafe(&File{}, "File")
	if err != nil {
		panic(err)
	}
	err = registry.RegisterDataSafe(&File{}, "file")
	if err != nil {
		panic(err)
	}
}

type writeRequest struct {
	key  string
	data string
	back chan<- error
}

type readRequest struct {
	key  string
	back chan<- string
}

type File struct {
	path    string
	write   chan writeRequest
	read    chan readRequest
	flushed chan bool
	start   sync.Once
	stop    context.CancelFunc
}

func (f *File) SaveWriter(key, data string) error {
	back := make(chan error, 1)
	f.write <- writeRequest{key: key, data: data, back: back}
	return <-back
}

func (f *File) LoadWriter(key string) (string, error) {
	back := make(chan string, 1)
	f.read <- readRequest{key: key, back: back}
	return <-back, nil
}

func (f *File) LoadConfig(data []byte) error {
	run := false

	stat, err := os.Stat(string(data))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			err = os.MkdirAll(string(data), 0700)
			if err != nil {
				return fmt.Errorf("can not create path '%s': %w", string(data), err)
			}
		} else {
			return fmt.Errorf("can not check path '%s': %w", string(data), err)
		}
	} else {
		if !stat.IsDir() {
			return fmt.Errorf("path '%s' is not a directory", string(data))
		}
	}

	// Remove temp files left behind by a crash mid-write; pending writes
	// were never renamed into place, so they are incomplete by definition.
	entries, err := os.ReadDir(string(data))
	if err != nil {
		return fmt.Errorf("can not list path '%s': %w", string(data), err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			if err := os.Remove(filepath.Join(string(data), e.Name())); err != nil {
				log.Println("file: can not remove stale temp file:", err)
			}
		}
	}

	f.start.Do(func() {
		f.path = string(data)
		f.write = make(chan writeRequest, 10)
		f.read = make(chan readRequest, 1)
		f.flushed = make(chan bool, 1)
		run = true
		ctx := context.Background()
		ctx, f.stop = context.WithCancel(ctx)
		go f.worker(ctx)
	})

	if !run {
		return errors.New("file data safe already loaded")
	}
	return nil
}

func (*File) IsPermanent() bool {
	return true
}

func (f *File) FlushAndClose() {
	f.stop()
	<-f.flushed
	f.write = nil
	f.read = nil
}

// writeFile stores data atomically: it writes to a temporary file (created
// with 0600 permissions) and renames it over the target, so a crash can never
// leave a truncated document behind.
func (f *File) writeFile(key, data string) error {
	path := filepath.Join(f.path, key)
	tmp, err := os.CreateTemp(f.path, ".tmp-*")
	if err != nil {
		return fmt.Errorf("file write: can not create temp file: %w", err)
	}
	_, werr := tmp.WriteString(data)
	cerr := tmp.Close()
	if werr != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("file write: can not write data: %w", werr)
	}
	if cerr != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("file write: can not close temp file: %w", cerr)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("file write: can not rename to target: %w", err)
	}
	return nil
}

func (*File) generateKey(key string) string {
	key = strings.ReplaceAll(key, "/", "﷒")                      // U+FDD2
	key = strings.ReplaceAll(key, string(os.PathSeparator), "﷒") // U+FDD2
	key = strings.ReplaceAll(key, ".", "﷓")                      // U+FDD3
	return key
}

func (f *File) worker(ctx context.Context) {
	closer := ctx.Done()
	var closer2 <-chan time.Time
	var t *time.Timer

	for {
		select {
		case d := <-f.write:
			d.key = f.generateKey(d.key)
			d.back <- f.writeFile(d.key, d.data)
			if t != nil {
				if !t.Stop() {
					<-t.C
				}
				t.Reset(1 * time.Second)
				closer2 = t.C
			}
		case d := <-f.read:
			d.key = f.generateKey(d.key)
			func() {
				path := filepath.Join(f.path, d.key)
				b, err := os.ReadFile(path)
				if err != nil {
					if !errors.Is(err, fs.ErrNotExist) {
						log.Println("file read: can not read data:", err)
					}
					d.back <- ""
					return
				}
				d.back <- string(b)
			}()
		case <-closer:
			// Wait 1s if writes occur
			// This should avoid mussing writes
			closer = nil
			t = time.NewTimer(1 * time.Second)
			closer2 = t.C
		case <-closer2:
			log.Println("file: finished flush")
			f.flushed <- true
			close(f.flushed)
			return
		}
	}
}
