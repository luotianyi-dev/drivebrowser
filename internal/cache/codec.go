package cache

import (
	"errors"
	"time"

	"drivebrowser/internal/gdrive"
)

//go:generate go run github.com/tinylib/msgp -file=codec.go -o=codec_gen.go -unexported -io=false -tests=false

var errTrailingBytes = errors.New("Unexpected trailing bytes in MessagePack payload")

type childRecord struct {
	ID           string    `msg:"id"`
	Name         string    `msg:"n"`
	MIMEType     string    `msg:"m"`
	Size         *int64    `msg:"s,omitempty"`
	MD5Checksum  string    `msg:"md5,omitempty"`
	ModifiedTime time.Time `msg:"mt"`
	Trashed      bool      `msg:"tr,omitempty"`
	CanDownload  *bool     `msg:"cd,omitempty"`
	TotalSize    *int64    `msg:"ts,omitempty"`
}

type dirRecord struct {
	FolderID      string        `msg:"id"`
	RelPath       string        `msg:"rp,omitempty"`
	HasRelPath    bool          `msg:"hrp,omitempty"`
	Children      []childRecord `msg:"c"`
	TotalSize     *int64        `msg:"ts,omitempty"`
	FetchedAt     time.Time     `msg:"fa"`
	SoftExpiresAt time.Time     `msg:"se"`
}

type checksumRecord struct {
	Valid   bool   `msg:"v"`
	Content string `msg:"c,omitempty"`
}

type cooldownRecord struct {
	BlockedUntil time.Time `msg:"bu"`
	LastDuration int64     `msg:"ld"`
}

func marshalCachedDir(dir CachedDir) ([]byte, error) {
	children := make([]childRecord, len(dir.Children))
	for i, c := range dir.Children {
		children[i] = childRecord{
			ID:           c.Item.ID,
			Name:         c.Item.Name,
			MIMEType:     c.Item.MIMEType,
			Size:         c.Item.Size,
			MD5Checksum:  c.Item.MD5Checksum,
			ModifiedTime: c.Item.ModifiedTime,
			Trashed:      c.Item.Trashed,
			CanDownload:  c.Item.Capabilities.CanDownload,
			TotalSize:    c.TotalSize,
		}
	}
	rec := dirRecord{
		FolderID:      dir.FolderID,
		RelPath:       dir.RelPath,
		HasRelPath:    dir.HasRelPath,
		Children:      children,
		TotalSize:     dir.TotalSize,
		FetchedAt:     dir.FetchedAt,
		SoftExpiresAt: dir.SoftExpiresAt,
	}
	return rec.MarshalMsg(make([]byte, 0, rec.Msgsize()))
}

func unmarshalCachedDir(raw []byte) (CachedDir, error) {
	var rec dirRecord
	rem, err := rec.UnmarshalMsg(raw)
	if err != nil {
		return CachedDir{}, err
	}
	if len(rem) != 0 {
		return CachedDir{}, errTrailingBytes
	}
	children := make([]CachedChild, len(rec.Children))
	for i, c := range rec.Children {
		item := gdrive.Item{
			ID:           c.ID,
			Name:         c.Name,
			MIMEType:     c.MIMEType,
			Size:         c.Size,
			MD5Checksum:  c.MD5Checksum,
			ModifiedTime: c.ModifiedTime,
			Trashed:      c.Trashed,
		}
		item.Capabilities.CanDownload = c.CanDownload
		children[i] = CachedChild{
			Item:      item,
			TotalSize: c.TotalSize,
		}
	}
	return CachedDir{
		FolderID:      rec.FolderID,
		RelPath:       rec.RelPath,
		HasRelPath:    rec.HasRelPath,
		Children:      children,
		TotalSize:     rec.TotalSize,
		FetchedAt:     rec.FetchedAt,
		SoftExpiresAt: rec.SoftExpiresAt,
	}, nil
}

func marshalChecksum(cs cachedChecksum) ([]byte, error) {
	rec := checksumRecord{Valid: cs.Valid, Content: cs.Content}
	return rec.MarshalMsg(make([]byte, 0, rec.Msgsize()))
}

func unmarshalChecksum(raw []byte) (cachedChecksum, error) {
	var rec checksumRecord
	rem, err := rec.UnmarshalMsg(raw)
	if err != nil {
		return cachedChecksum{}, err
	}
	if len(rem) != 0 {
		return cachedChecksum{}, errTrailingBytes
	}
	return cachedChecksum{Valid: rec.Valid, Content: rec.Content}, nil
}

func marshalCooldown(cd cooldownState) ([]byte, error) {
	rec := cooldownRecord{
		BlockedUntil: cd.BlockedUntil,
		LastDuration: int64(cd.LastDuration),
	}
	return rec.MarshalMsg(make([]byte, 0, rec.Msgsize()))
}

func unmarshalCooldown(raw []byte) (cooldownState, error) {
	var rec cooldownRecord
	rem, err := rec.UnmarshalMsg(raw)
	if err != nil {
		return cooldownState{}, err
	}
	if len(rem) != 0 {
		return cooldownState{}, errTrailingBytes
	}
	return cooldownState{
		BlockedUntil: rec.BlockedUntil,
		LastDuration: time.Duration(rec.LastDuration),
	}, nil
}
