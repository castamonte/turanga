package nostr

import (
	"bufio"
	"encoding/hex"
	"log"
	"net"
	"os"
	"strings"
	"sync"

	"turanga/config"

	"github.com/nbd-wtf/go-nostr/nip19"
)

// Blacklist хранит список заблокированных публичных ключей, хешей файлов и адресов клиентов.
type Blacklist struct {
	pubkeys    map[string]bool
	fileHashes map[string]bool
	addresses  map[string]bool
	mutex      sync.RWMutex
}

// NewBlacklist создает новый экземпляр чёрного списка
func NewBlacklist() *Blacklist {
	return &Blacklist{
		pubkeys:    make(map[string]bool),
		fileHashes: make(map[string]bool),
		addresses:  make(map[string]bool),
		mutex:      sync.RWMutex{},
	}
}

// LoadFromFile загружает чёрный список из файла
func (bl *Blacklist) LoadFromFile(filename string) error {
	cfg := config.GetConfig()
	bl.mutex.Lock()
	defer bl.mutex.Unlock()

	// Очищаем существующие списки
	bl.pubkeys = make(map[string]bool)
	bl.fileHashes = make(map[string]bool)
	bl.addresses = make(map[string]bool)

	file, err := os.Open(filename)
	if err != nil {
		if os.IsNotExist(err) {
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] Файл чёрного списка %s не найден, создается пустой список", filename)
			}
			return nil
		}
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	lineNumber := 0

	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())

		// Пропускаем пустые строки и комментарии
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Определяем тип записи по формату
		if hash, ok := normalizeFileHash(line); ok {
			bl.fileHashes[hash] = true
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] file_hash %s в чёрный список", hash)
			}
		} else if pubkey, ok := normalizePubkey(line); ok {
			bl.pubkeys[pubkey] = true
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] pubkey %s в чёрный список", line)
			}
		} else if addr, ok := normalizeAddress(line); ok {
			bl.addresses[addr] = true
			if cfg != nil && cfg.Debug {
				log.Printf("[DEBUG] address %s в чёрный список", addr)
			}
		} else {
			log.Printf("WARNING: неизвестный формат в строке %d чёрного списка: %s", lineNumber, line)
		}
	}

	if err := scanner.Err(); err != nil {
		return err
	}

	log.Printf("Чёрный список загружен: %d pubkeys, %d file hashes, %d addresses", len(bl.pubkeys), len(bl.fileHashes), len(bl.addresses))
	return nil
}

// normalizeAddress нормализует IP-адрес клиента или I2P-адрес назначения.
// Возвращает каноническое значение и признак валидности.
func normalizeAddress(value string) (string, bool) {
	value = strings.TrimSpace(strings.ToLower(value))
	if value == "" {
		return "", false
	}
	if host, _, err := net.SplitHostPort(value); err == nil && host != "" {
		value = host
	}
	value = strings.TrimPrefix(strings.TrimSuffix(value, "]"), "[")
	if ip := net.ParseIP(value); ip != nil {
		return ip.String(), true
	}
	if isI2PBlacklistAddress(value) {
		return value, true
	}
	return "", false
}

func isI2PBlacklistAddress(value string) bool {
	if strings.HasSuffix(value, ".i2p") {
		if strings.HasSuffix(value, ".b32.i2p") {
			name := strings.TrimSuffix(value, ".b32.i2p")
			if len(name) != 52 {
				return false
			}
			for i := 0; i < len(name); i++ {
				c := name[i]
				if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
					return false
				}
			}
			return true
		}
		name := strings.TrimSuffix(value, ".i2p")
		if name == "" || len(name) > 63 {
			return false
		}
		for i := 0; i < len(name); i++ {
			c := name[i]
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
				continue
			}
			return false
		}
		return name[0] != '-' && name[len(name)-1] != '-'
	}
	// Полный I2P destination (base64/base64url, SAM/i2pkeys формат) — длинная строка.
	if len(value) < 516 || len(value) > 4096 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '~' || c == '+' || c == '/' || c == '=' {
			continue
		}
		return false
	}
	return true
}

// normalizeFileHash нормализует и проверяет file_hash (xxhash64, 16 hex-символов).
func normalizeFileHash(fileHash string) (string, bool) {
	fileHash = strings.TrimSpace(strings.ToLower(fileHash))
	if len(fileHash) != 16 {
		return "", false
	}
	if _, err := hex.DecodeString(fileHash); err != nil {
		return "", false
	}
	return fileHash, true
}

// normalizePubkey нормализует публичный ключ Nostr в hex (64 символа, нижний регистр).
// Поддерживаются hex/0x-hex и npub (bech32, nip19).
func normalizePubkey(pubkey string) (string, bool) {
	pubkey = strings.TrimSpace(pubkey)
	if pubkey == "" {
		return "", false
	}

	if strings.HasPrefix(strings.ToLower(pubkey), "npub1") {
		prefix, value, err := nip19.Decode(pubkey)
		if err != nil || prefix != "npub" {
			return "", false
		}
		hexKey, ok := value.(string)
		if !ok {
			return "", false
		}
		return normalizeHexPubkey(hexKey)
	}

	return normalizeHexPubkey(pubkey)
}

func normalizeHexPubkey(hexKey string) (string, bool) {
	hexKey = strings.TrimSpace(hexKey)
	if strings.HasPrefix(strings.ToLower(hexKey), "0x") {
		hexKey = hexKey[2:]
	}
	if len(hexKey) != 64 {
		return "", false
	}
	if _, err := hex.DecodeString(hexKey); err != nil {
		return "", false
	}
	return strings.ToLower(hexKey), true
}

// isPubkeyEntry распознаёт публичный ключ в формате npub (bech32, nip19) или
// hex (64 символа, допускается префикс 0x).
func isPubkeyEntry(line string) bool {
	_, ok := normalizePubkey(line)
	return ok
}

// IsPubkeyBlocked проверяет, заблокирован ли публичный ключ
func (bl *Blacklist) IsPubkeyBlocked(pubkey string) bool {
	normalized, ok := normalizePubkey(pubkey)
	if !ok {
		return false
	}

	bl.mutex.RLock()
	defer bl.mutex.RUnlock()
	return bl.pubkeys[normalized]
}

// IsFileHashBlocked проверяет, заблокирован ли хеш файла
func (bl *Blacklist) IsFileHashBlocked(fileHash string) bool {
	normalized, ok := normalizeFileHash(fileHash)
	if !ok {
		return false
	}

	bl.mutex.RLock()
	defer bl.mutex.RUnlock()
	return bl.fileHashes[normalized]
}

// IsAddressBlocked проверяет, заблокирован ли IP/I2P-адрес клиента.
func (bl *Blacklist) IsAddressBlocked(addr string) bool {
	normalized, ok := normalizeAddress(addr)
	if !ok {
		return false
	}
	bl.mutex.RLock()
	defer bl.mutex.RUnlock()
	return bl.addresses[normalized]
}

// AddAddress добавляет IP/I2P-адрес клиента в чёрный список.
// Возвращает true, если адрес валиден и сохранён (или уже был в списке).
func (bl *Blacklist) AddAddress(addr string) bool {
	normalized, ok := normalizeAddress(addr)
	if !ok {
		return false
	}
	bl.mutex.Lock()
	defer bl.mutex.Unlock()
	bl.addresses[normalized] = true
	return true
}

// AddPubkey добавляет публичный ключ в чёрный список.
// Возвращает true, если ключ валиден и сохранён (или уже был в списке).
func (bl *Blacklist) AddPubkey(pubkey string) bool {
	normalized, ok := normalizePubkey(pubkey)
	if !ok {
		return false
	}

	bl.mutex.Lock()
	defer bl.mutex.Unlock()
	bl.pubkeys[normalized] = true
	return true
}

// AddFileHash добавляет хеш файла в чёрный список.
// Возвращает true, если хеш валиден и сохранён (или уже был в списке).
func (bl *Blacklist) AddFileHash(fileHash string) bool {
	normalized, ok := normalizeFileHash(fileHash)
	if !ok {
		return false
	}

	bl.mutex.Lock()
	defer bl.mutex.Unlock()
	bl.fileHashes[normalized] = true
	return true
}

// SaveToFile сохраняет чёрный список в файл
func (bl *Blacklist) SaveToFile(filename string) error {
	bl.mutex.RLock()
	defer bl.mutex.RUnlock()

	file, err := os.Create(filename)
	if err != nil {
		return err
	}
	defer file.Close()

	writer := bufio.NewWriter(file)
	defer writer.Flush()

	// Записываем pubkeys
	for pubkey := range bl.pubkeys {
		if _, err := writer.WriteString(pubkey + "\n"); err != nil {
			return err
		}
	}

	// Записываем file hashes
	for fileHash := range bl.fileHashes {
		if _, err := writer.WriteString(fileHash + "\n"); err != nil {
			return err
		}
	}

	// Записываем адреса клиентов (IP/I2P).
	for addr := range bl.addresses {
		if _, err := writer.WriteString(addr + "\n"); err != nil {
			return err
		}
	}

	return nil
}

// GetAllBlockedFileHashes возвращает все заблокированные хеши файлов
func (bl *Blacklist) GetAllBlockedFileHashes() []string {
	bl.mutex.RLock()
	defer bl.mutex.RUnlock()

	hashes := make([]string, 0, len(bl.fileHashes))
	for hash := range bl.fileHashes {
		hashes = append(hashes, hash)
	}
	return hashes
}

// NewTestClientWithBlacklist создаёт минимальный клиент с заданным blacklist (для тестов).
func NewTestClientWithBlacklist(bl *Blacklist, cfg *config.Config) *Client {
	return &Client{blacklist: bl, cfg: cfg}
}
