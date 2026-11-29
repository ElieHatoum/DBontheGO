package storage

import (
	"bufio"
	"encoding/binary"
	"io"
	"os"
)

// Log is the append-only log file under a KV.
type Log struct {
	FileName string
	fp       *os.File
}

// Open opens or creates the log file and fsyncs its directory.
func (log *Log) Open() (err error) {
	log.fp, err = createFileSync(log.FileName)
	return err
}

// Close closes the log file.
func (log *Log) Close() error {
	return log.fp.Close()
}

// Write appends one record holding all ops: one write and one fsync.
func (log *Log) Write(ops []Op) error {
	if _, err := log.fp.Write(encodeRecord(ops)); err != nil {
		return err
	}
	return log.fp.Sync() // fsync
}

// Replay reads the log from the start and calls fn with the ops of every valid
// record, in order. fn must not retain the slices. At the first bad record
// (truncated, bad checksum or malformed) the file is truncated at the end of
// the last good record. On return the file offset is at the end of the file.
func (log *Log) Replay(fn func(ops []Op)) error {
	st, err := log.fp.Stat()
	if err != nil {
		return err
	}
	size := st.Size()
	if _, err = log.fp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	r := bufio.NewReaderSize(log.fp, 1<<20)
	var good int64
	for good < size {
		var header [recHeaderLen]byte
		if _, err = io.ReadFull(r, header[:]); err != nil {
			if isTruncation(err) {
				break
			}
			return err
		}
		plen := int64(binary.LittleEndian.Uint32(header[4:8]))
		if plen > size-good-recHeaderLen {
			break
		}
		payload := make([]byte, plen)
		if _, err = io.ReadFull(r, payload); err != nil {
			if isTruncation(err) {
				break
			}
			return err
		}
		if checkRecord(header, payload) != nil {
			break
		}
		ops, perr := decodePayload(payload)
		if perr != nil {
			break
		}
		fn(ops)
		good += recHeaderLen + plen
	}
	if good < size {
		if err = log.fp.Truncate(good); err != nil {
			return err
		}
		if err = log.fp.Sync(); err != nil {
			return err
		}
	}
	_, err = log.fp.Seek(good, io.SeekStart)
	return err
}

func isTruncation(err error) bool {
	return err == io.EOF || err == io.ErrUnexpectedEOF
}
