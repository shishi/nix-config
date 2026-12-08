package safety

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// 判定の再利用は会話ごとのファイルに置き、flock で直列化する。鍵には会話・方針の版・
// ツール・分類・作業ディレクトリ・対象・コマンドの全文・ファイル操作の引数・利用者の発言を含め、
// どれかが違えば再利用しない。
// 再利用するのは判定役が許可した判定だけ。ask と deny は後の発言で変わりうるため残さない。

type cacheEntry struct {
	Decision  Decision `json:"decision"`
	Reason    string   `json:"reason"`
	ExpiresAt int64    `json:"expires_at"`
}

type cacheFile struct {
	Entries map[string]cacheEntry `json:"entries"`
}

// Cache は会話単位の判定キャッシュ。
type Cache struct {
	Dir string
	TTL time.Duration
	Now func() time.Time
}

func (c Cache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Cacheable は兆候がすべて再利用を認める分類かを返す。
func Cacheable(signals []RiskSignal, allowed []RiskCategory) bool {
	if len(signals) == 0 {
		return false
	}
	ok := map[RiskCategory]bool{}
	for _, k := range allowed {
		ok[k] = true
	}
	for _, s := range signals {
		if !ok[s.Category] {
			return false
		}
	}
	return true
}

// CacheState は鍵に含める、操作の文字列の外にある状態。変われば再利用しない。
type CacheState struct {
	// UserRequests は利用者の発言。新しい発言 (承認の撤回を含む) があれば鍵が変わる。
	UserRequests []string
}

func hashString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// CacheKey は再利用の鍵。
func CacheKey(req ActionRequest, policyVersion string, signals []RiskSignal, state CacheState) string {
	cats := map[string]bool{}
	targets := map[string]bool{}
	for _, s := range signals {
		cats[string(s.Category)] = true
		for _, t := range s.Targets {
			targets[t] = true
		}
	}
	action := req.CommandLine
	argsHash := ""
	if action == "" {
		action = strings.Join(req.Paths, "\x00")
		// ファイル操作は対象のパスが同じでも内容 (書き込む本文・置換の前後) が違えば別の操作。
		// json.Marshal は map の鍵を並べ替えるので、同じ引数なら同じ文字列になる。
		b, _ := json.Marshal(req.Args)
		argsHash = hashString(string(b))
	}
	users, _ := json.Marshal(state.UserRequests)
	parts := []string{
		"conversation=" + req.ConversationID,
		"policy=" + policyVersion,
		"tool=" + req.ToolName,
		"categories=" + strings.Join(sortedKeys(cats), ","),
		"cwd=" + filepath.Clean(newPathCtx(req).cwd),
		"targets=" + strings.Join(sortedKeys(targets), "\x00"),
		// 引用やヒアドキュメントの中や前後の空白・改行の違いも別のコマンドなので、そのまま使う
		"action=" + action,
		"args=" + argsHash,
		"user_requests=" + hashString(string(users)),
	}
	return hashString(strings.Join(parts, "\n"))
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (c Cache) path(conversationID string) string {
	sum := sha256.Sum256([]byte(conversationID))
	return filepath.Join(c.Dir, hex.EncodeToString(sum[:])+".json")
}

func (c Cache) withLock(conversationID string, exclusive bool, fn func(f *os.File) error) error {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(c.path(conversationID), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn(f)
}

func readCacheFile(f *os.File) cacheFile {
	var cf cacheFile
	if _, err := f.Seek(0, 0); err == nil {
		_ = json.NewDecoder(f).Decode(&cf)
	}
	if cf.Entries == nil {
		cf.Entries = map[string]cacheEntry{}
	}
	return cf
}

// Get は有効な判定を返す。
func (c Cache) Get(conversationID, key string) (cacheEntry, bool) {
	var hit cacheEntry
	var found bool
	_ = c.withLock(conversationID, false, func(f *os.File) error {
		cf := readCacheFile(f)
		e, ok := cf.Entries[key]
		if ok && e.ExpiresAt > c.now().Unix() {
			hit, found = e, true
		}
		return nil
	})
	return hit, found
}

// Put は判定を保存し、期限切れの項目を捨てる。
func (c Cache) Put(conversationID, key string, e cacheEntry) error {
	return c.withLock(conversationID, true, func(f *os.File) error {
		cf := readCacheFile(f)
		now := c.now().Unix()
		for k, v := range cf.Entries {
			if v.ExpiresAt <= now {
				delete(cf.Entries, k)
			}
		}
		e.ExpiresAt = now + int64(c.TTL/time.Second)
		cf.Entries[key] = e
		data, err := json.Marshal(cf)
		if err != nil {
			return err
		}
		if err := f.Truncate(0); err != nil {
			return err
		}
		_, err = f.WriteAt(data, 0)
		return err
	})
}
