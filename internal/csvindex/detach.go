package csvindex

import (
	"errors"
	"fmt"
	"os"

	"github.com/edsrzf/mmap-go"
)

// Detach has f read a copy, in the temp folder, of the file it maps, if
// that is the file of, and lets the file itself go. Some file systems
// refuse to replace a file that is mapped (see tui's saveOrder.replace).
// It waits for the index. Once
// done, it does nothing more. On an error f reads what it did before.
//
// Everything that reads the mapping after the index is done holds f.mu
// throughout, so the swap waits for it.
func (f *File) Detach(of os.FileInfo) error {
	if f.opened == nil || !os.SameFile(f.opened, of) {
		return nil
	}
	f.wg.Wait()
	copied, err := f.copyMapping()
	if err != nil {
		return fmt.Errorf("copying it to the temp folder: %w", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || f.data == nil || f.detached {
		return copied.release()
	}
	f.detached = true
	old := f.data
	if copied.data != nil {
		// What is left out of content at the front is the BOM.
		f.content = copied.data[len(old)-len(f.content):]
	}
	f.data, f.copyPath = copied.data, copied.path
	if f.osFile != nil {
		_ = f.osFile.Close()
		f.osFile = nil
	}
	return old.Unmap()
}

// mappedCopy is a mapped file in the temp folder. path is "" once the file
// has no name left to remove.
type mappedCopy struct {
	data mmap.MMap
	path string
}

func (c mappedCopy) release() error {
	var err error
	if c.data != nil {
		err = c.data.Unmap()
	}
	if c.path != "" {
		err = errors.Join(err, os.Remove(c.path))
	}
	return err
}

// copyMapping copies what f maps to a temp file, and maps that. There is
// nothing to copy for Shift_JIS, whose rows are read from its decoding.
func (f *File) copyMapping() (c mappedCopy, err error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.closed || f.data == nil || f.detached || f.encoding == EncodingShiftJIS {
		return c, nil
	}
	tmp, err := createCopy()
	if err != nil {
		return c, err
	}
	c.path = tmp.Name()
	if _, err = tmp.Write(f.data); err == nil {
		c.data, err = mmap.Map(tmp, mmap.RDONLY, 0)
	}
	err = errors.Join(err, tmp.Close())
	// The mapping outlives the name, so nothing is left however csvless
	// ends; where it can't be removed yet, Close does.
	if os.Remove(c.path) == nil {
		c.path = ""
	}
	if err != nil {
		_ = c.release()
		return mappedCopy{}, err
	}
	return c, nil
}
