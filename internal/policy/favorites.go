package policy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Favorites are local user preferences. Never add them to the Mihomo YAML
// or infer them from connections. Only explicit SaveFavorites writes to disk.
const favoritesFile = "rule-favorites.json"

func normalizeFavorite(f Favorite) (Favorite, error) {
	q, err := normalize(f.Query)
	if err != nil {
		return Favorite{}, err
	}
	f.Query = q
	f.Expected = strings.TrimSpace(f.Expected)
	if f.Expected == "" || strings.ContainsAny(f.Expected, ",\r\n") {
		return Favorite{}, errors.New("请选择期望策略")
	}
	return f, nil
}

// WithFavorite inserts or updates one exact query without mutating the old
// slice. TCP and UDP, ports, applications and inbound metadata stay distinct.
func WithFavorite(old []Favorite, f Favorite) ([]Favorite, error) {
	f, err := normalizeFavorite(f)
	if err != nil {
		return nil, err
	}
	out := slices.Clone(old)
	for i, prior := range out {
		if prior.Query == f.Query {
			out[i] = f
			return out, nil
		}
	}
	return append(out, f), nil
}

func LoadFavorites(dir string) ([]Favorite, error) {
	if dir == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(dir, favoritesFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Favorite
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, errors.New("无法读取收藏目标，已保留原文件")
	}
	return validateFavorites(list)
}

func validateFavorites(list []Favorite) ([]Favorite, error) {
	out := make([]Favorite, 0, len(list))
	seen := make(map[Query]bool)
	for _, f := range list {
		n, err := normalizeFavorite(f)
		if err != nil {
			return nil, err
		}
		if seen[n.Query] {
			return nil, errors.New("同一收藏目标存在重复期望")
		}
		seen[n.Query] = true
		out = append(out, n)
	}
	return out, nil
}

func SaveFavorites(dir string, list []Favorite) error {
	if dir == "" {
		return errors.New("缺少收藏目录")
	}
	normalized, err := validateFavorites(list)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".rule-favorites-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(data, '\n')); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, favoritesFile))
}
