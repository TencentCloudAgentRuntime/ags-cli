package token

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("token cache", func() {
	It("rejects symlink cache files", func() {
		dir := GinkgoT().TempDir()
		target := filepath.Join(dir, "real.json")
		Expect(os.WriteFile(target, []byte(`{"version":1,"tokens":{}}`), 0o600)).To(Succeed())
		link := filepath.Join(dir, "tokens.json")
		Expect(os.Symlink(target, link)).To(Succeed())
		cache := &Cache{path: link, lockPath: link + ".lock"}
		_, err := cache.loadLocked()
		Expect(err).To(HaveOccurred())
	})

	It("quarantines corrupted cache files", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "tokens.json")
		Expect(os.WriteFile(path, []byte("{bad json"), 0o600)).To(Succeed())
		cache := &Cache{path: path, lockPath: path + ".lock"}
		_, err := cache.loadLocked()
		Expect(err).To(HaveOccurred())
		matches, err := filepath.Glob(path + ".corrupt-*")
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(HaveLen(1))
	})

	It("uses the platform lock policy for valid cache reads", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "tokens.json")
		Expect(os.WriteFile(path, []byte(`{"version":1,"tokens":{"ins-1":{"access_token":"tok-1"}}}`), 0o600)).To(Succeed())
		cache := &Cache{path: path, lockPath: path + ".lock"}

		token, found := cache.Get("ins-1")
		Expect(found).To(BeTrue())
		Expect(token).To(Equal("tok-1"))
		ids, err := cache.List()
		Expect(err).NotTo(HaveOccurred())
		Expect(ids).To(Equal([]string{"ins-1"}))

		_, statErr := os.Stat(cache.lockPath)
		if lockFreeReadSupported {
			Expect(os.IsNotExist(statErr)).To(BeTrue())
		} else {
			Expect(statErr).NotTo(HaveOccurred())
		}
	})

	It("rejects symlinks and quarantines corrupt files on the Get fast path", func() {
		dir := GinkgoT().TempDir()

		target := filepath.Join(dir, "real.json")
		Expect(os.WriteFile(target, []byte(`{"version":1,"tokens":{"ins-1":{"access_token":"secret"}}}`), 0o600)).To(Succeed())
		link := filepath.Join(dir, "link.json")
		Expect(os.Symlink(target, link)).To(Succeed())
		linkCache := &Cache{path: link, lockPath: link + ".lock"}
		token, found := linkCache.Get("ins-1")
		Expect(token).To(Equal(""))
		Expect(found).To(BeFalse())
		_, err := linkCache.List()
		Expect(err).To(HaveOccurred())

		corrupt := filepath.Join(dir, "tokens.json")
		Expect(os.WriteFile(corrupt, []byte("{bad json"), 0o600)).To(Succeed())
		corruptCache := &Cache{path: corrupt, lockPath: corrupt + ".lock"}
		token, found = corruptCache.Get("ins-1")
		Expect(token).To(Equal(""))
		Expect(found).To(BeFalse())
		matches, err := filepath.Glob(corrupt + ".corrupt-*")
		Expect(err).NotTo(HaveOccurred())
		Expect(matches).To(HaveLen(1))
	})
})

func TestCacheConcurrentSetAndGetIsRaceFree(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tokens.json")
	cache := &Cache{path: path, lockPath: path + ".lock"}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			instanceID := fmt.Sprintf("ins-%d", i)
			for attempt := 0; attempt < 10; attempt++ {
				if err := cache.Set(instanceID, fmt.Sprintf("tok-%d-%d", i, attempt)); err != nil {
					t.Errorf("Set(%s) failed: %v", instanceID, err)
					return
				}
				cache.Get(instanceID)
				if _, err := cache.List(); err != nil {
					t.Errorf("List() failed: %v", err)
					return
				}
			}
		}(i)
	}
	wg.Wait()

	final, err := cache.List()
	if err != nil {
		t.Fatalf("List() failed: %v", err)
	}
	if len(final) != 8 {
		t.Fatalf("List() = %v, want 8 entries", final)
	}
}

func TestInspectReadOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, CacheDir)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, CacheFile)
	for _, tc := range []struct {
		data    string
		count   int
		corrupt bool
	}{
		{`{"version":1,"tokens":{"ins-1":{"access_token":"tok-1"}}}`, 1, false},
		{"{", 0, true},
	} {
		if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		if count, err := InspectReadOnly(); count != tc.count || (err != nil) != tc.corrupt {
			t.Errorf("count=%d err=%v", count, err)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || files[0].Name() != CacheFile {
			t.Fatalf("directory changed: %v, %v", files, err)
		}
		if raw, err := os.ReadFile(path); err != nil || string(raw) != tc.data {
			t.Fatal("cache changed")
		}
	}
}
