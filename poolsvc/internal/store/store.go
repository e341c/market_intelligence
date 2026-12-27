// Package store хранит сделки в JSONL-файлах по дням и checkpoint.
package store

import (
	"bufio"         // построчное чтение
	"encoding/json" // формат строк
	"errors"        // проверка отсутствия файла
	"fmt"           // ошибки
	"io"            // конец файла
	"io/fs"         // fs.ErrNotExist
	"os"            // файлы
	"path/filepath" // пути
	"sort"          // порядок файлов
	"strings"       // обрезка пробелов
	"time"          // дата файла

	"poolsvc/internal/market" // тип Swap
)

// Store - каталог с данными.
type Store struct {
	dir string // корневой каталог
}

// Open создаёт каталоги и возвращает хранилище.
func Open(dir string) (*Store, error) {
	return &Store{dir: dir}, os.MkdirAll(filepath.Join(dir, "raw"), 0o755)
}

// Append дописывает сделку в файл дня (UTC) и сбрасывает на диск.
func (s *Store) Append(sw market.Swap) error {
	name := time.Unix(sw.Time, 0).UTC().Format("2006-01-02") + ".jsonl" // имя файла - дата
	f, err := os.OpenFile(filepath.Join(s.dir, "raw", name), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(sw)
	if err != nil {
		return err
	}
	// Если после сбоя последняя строка оборвана, начинаем с новой.
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1) // последний байт файла
		if _, err := f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			b = append([]byte{'\n'}, b...)
		}
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

// Load читает все сделки, пропуская дубли по подписи и повреждённые строки.
func (s *Store) Load() ([]market.Swap, error) {
	files, err := filepath.Glob(filepath.Join(s.dir, "raw", "*.jsonl"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)       // имена-даты сортируются по времени
	seen := map[string]bool{} // уже прочитанные подписи
	var out []market.Swap
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		r := bufio.NewReader(f)
		for {
			line, err := r.ReadBytes('\n')
			var sw market.Swap
			if json.Unmarshal(line, &sw) == nil && sw.Signature != "" && sw.BaseQty > 0 && !seen[sw.Signature] {
				seen[sw.Signature] = true
				out = append(out, sw)
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				f.Close()
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
		f.Close()
	}
	// Догруженная история дописывается позже живых сделок, поэтому сортируем по времени.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out, nil
}

// Checkpoint возвращает последнюю обработанную подпись ("" при первом запуске).
func (s *Store) Checkpoint() (string, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, "checkpoint"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), err
}

// SaveCheckpoint атомарно записывает подпись: временный файл, затем rename.
func (s *Store) SaveCheckpoint(sig string) error {
	path := filepath.Join(s.dir, "checkpoint")
	if err := os.WriteFile(path+".tmp", []byte(sig), 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
