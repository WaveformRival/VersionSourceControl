package workspace

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const watchMask = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
	windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE | windows.FILE_NOTIFY_CHANGE_CREATION

// dirWatch is one ReadDirectoryChangesW loop. The read is overlapped, so that
// it is already armed when the watch is started and can be canceled without a race.
type dirWatch struct {
	handle, event windows.Handle
	buf           []byte
	ov            windows.Overlapped
	done          chan struct{}

	mu      sync.Mutex // orders the next read against stop
	stopped bool
}

// watchDir reports the changes below root (04 §4.2).
func watchDir(root string, bufSize int, sink watchSink) (func(), error) {
	vol, err := windows.UTF16PtrFromString(filepath.VolumeName(root) + `\`)
	if err != nil {
		return nil, err
	}
	if windows.GetDriveType(vol) == windows.DRIVE_REMOTE {
		return nil, errRemoteDrive
	}
	long := root
	if len(long) >= 248 && !strings.HasPrefix(long, `\\`) {
		long = `\\?\` + filepath.Clean(long)
	}
	name, err := windows.UTF16PtrFromString(long)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", root, err)
	}
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(h) // the event error is what matters
		return nil, fmt.Errorf("create an event: %w", err)
	}
	d := &dirWatch{handle: h, event: ev, buf: make([]byte, bufSize), done: make(chan struct{})}
	if err := d.read(); err != nil {
		d.close()
		return nil, fmt.Errorf("watch %s: %w", root, err)
	}
	go d.loop(sink)
	return sync.OnceFunc(d.stop), nil
}

// read asks for the next changes.
func (d *dirWatch) read() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return windows.ERROR_OPERATION_ABORTED
	}
	d.ov = windows.Overlapped{HEvent: d.event}
	return windows.ReadDirectoryChanges(d.handle, &d.buf[0], uint32(len(d.buf)), true, watchMask, nil, &d.ov, 0) //nolint:gosec // G115: a small buffer
}

func (d *dirWatch) loop(sink watchSink) {
	defer close(d.done)
	for {
		var n uint32
		err := windows.GetOverlappedResult(d.handle, &d.ov, &n, true)
		switch {
		case errors.Is(err, windows.ERROR_NOTIFY_ENUM_DIR), err == nil && n == 0:
			sink.overflowed()
		case errors.Is(err, windows.ERROR_OPERATION_ABORTED):
			return
		case err != nil:
			sink.failed(err)
			return
		default:
			sink.changed(parseChanges(d.buf[:n]))
		}
		if err := d.read(); err != nil {
			if !errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
				sink.failed(err)
			}
			return
		}
	}
}

// parseChanges reads the chain of FILE_NOTIFY_INFORMATION records.
func parseChanges(buf []byte) []fsChange {
	var out []fsChange
	for off := uint32(0); ; {
		info := (*windows.FileNotifyInformation)(unsafe.Pointer(&buf[off])) //nolint:gosec // G103: a record of the kernel
		name := unsafe.Slice(&info.FileName, info.FileNameLength/2)         //nolint:gosec // G103: the name follows the record
		out = append(out, fsChange{
			path: filepath.ToSlash(windows.UTF16ToString(name)),
			deep: info.Action != windows.FILE_ACTION_MODIFIED,
		})
		if info.NextEntryOffset == 0 {
			return out
		}
		off += info.NextEntryOffset
	}
}

func (d *dirWatch) stop() {
	d.mu.Lock()
	d.stopped = true
	_ = windows.CancelIoEx(d.handle, nil) // fails when no read is pending, which is as good
	d.mu.Unlock()
	<-d.done
	d.close()
}

func (d *dirWatch) close() {
	// Nothing was written through these handles, so closing cannot lose anything.
	_ = windows.CloseHandle(d.handle)
	_ = windows.CloseHandle(d.event)
}
