package memory

import (
	"context"
	"sort"
	"strings"
	"sync"
	"telesrv/internal/domain"
	"time"
)

// UserStore 是 store.UserStore 的内存实现。ID 与 PG identity 使用同一业务起点。
type UserStore struct {
	mu               sync.RWMutex
	byID             map[int64]domain.User
	nextID           int64
	usernameRegistry *CollectibleUsernameStore
	serviceAccounts  map[int64]bool
	// factcheckers — флаг factchecker (миграция 0214, раунд 64);
	// отсутствие записи = false, как у postgres.
	factcheckers map[int64]bool
	phoneBanned  map[int64]bool
	// usernameBanned — флаг username_banned (миграция 0220, раунд 70):
	// юзернейм удалённого аккаунта зарезервирован (открыть по нему аккаунт
	// и занять его нельзя). Отсутствие записи = false, как у postgres.
	usernameBanned map[int64]bool
	// smsjobsAvailable — флаг участия в peer-to-peer login program
	// (миграция 0216, раунд 65); отсутствие записи = false, как у postgres.
	smsjobsAvailable map[int64]bool
}

// NewUserStore 创建内存 UserStore。内置系统账号
// 预置进表，与 postgres 的迁移种子保持双 store 行为一致。
func NewUserStore() *UserStore {
	s := &UserStore{byID: make(map[int64]domain.User), nextID: domain.UserIDSequenceBase}
	for _, id := range domain.SystemUserIDs() {
		if u, ok := domain.SystemUserByID(id); ok {
			s.byID[u.ID] = u
		}
	}
	return s
}

// AttachUsernameRegistry gives the memory backend the same global username
// index the PostgreSQL stores share through peer_usernames.
func (s *UserStore) AttachUsernameRegistry(registry *CollectibleUsernameStore) {
	s.mu.Lock()
	s.usernameRegistry = registry
	s.mu.Unlock()
}

func (s *UserStore) ByID(_ context.Context, id int64) (domain.User, bool, error) {
	s.mu.RLock()
	u, ok := s.byID[id]
	s.mu.RUnlock()
	return u, ok, nil
}

func (s *UserStore) ByIDs(_ context.Context, ids []int64) ([]domain.User, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.User, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		if u, ok := s.byID[id]; ok {
			out = append(out, u)
		}
	}
	return out, nil
}

func (s *UserStore) ByPhone(_ context.Context, phone string) (domain.User, bool, error) {
	// bot/系统账号 phone 可为空串，空查询必须判未找到（与 postgres 行为一致）。
	if phone == "" {
		return domain.User{}, false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, u := range s.byID {
		if !u.Deleted && u.Phone == phone {
			return u, true, nil
		}
	}
	return domain.User{}, false, nil
}

func (s *UserStore) ByPhones(_ context.Context, phones []string) ([]domain.User, error) {
	if len(phones) == 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	want := make(map[string]struct{}, len(phones))
	for _, phone := range phones {
		if phone != "" {
			want[phone] = struct{}{}
		}
	}
	out := make([]domain.User, 0, len(want))
	seenIDs := map[int64]struct{}{}
	for _, u := range s.byID {
		if u.Deleted {
			continue
		}
		if _, ok := want[u.Phone]; !ok {
			continue
		}
		if _, ok := seenIDs[u.ID]; ok {
			continue
		}
		seenIDs[u.ID] = struct{}{}
		out = append(out, u)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *UserStore) ByUsername(ctx context.Context, username string) (domain.User, bool, error) {
	username = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(username, "@")))
	if username == "" {
		return domain.User{}, false, nil
	}
	s.mu.RLock()
	registry := s.usernameRegistry
	for _, u := range s.byID {
		if !u.Deleted && strings.ToLower(u.Username) == username {
			s.mu.RUnlock()
			return u, true, nil
		}
	}
	s.mu.RUnlock()
	if registry != nil {
		if peer, ok := registry.activeUsernamePeer(username, domain.PeerTypeUser); ok {
			return s.ByID(ctx, peer.ID)
		}
	}
	return domain.User{}, false, nil
}

func (s *UserStore) CheckUsername(_ context.Context, userID int64, username string) (bool, error) {
	username = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(username, "@")))
	if username == "" {
		return true, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for id, u := range s.byID {
		if strings.ToLower(u.Username) != username || id == userID {
			continue
		}
		// Активный владелец занимает имя. Удалённый аккаунт занимает имя,
		// только пока оно зарезервировано (users.username_banned, раунд 70):
		// незарезервированное имя удалённого аккаунта освобождается для
		// повторной регистрации, зарезервированное занять нельзя.
		if !u.Deleted || s.usernameBanned[id] {
			return false, nil
		}
	}
	return true, nil
}

func (s *UserStore) Search(_ context.Context, currentUserID int64, query, phoneQuery string, limit int) (domain.UserSearchResult, error) {
	if limit <= 0 {
		limit = 50
	}
	query = strings.ToLower(strings.TrimSpace(query))
	phoneQuery = strings.TrimSpace(phoneQuery)
	if query == "" {
		return domain.UserSearchResult{}, nil
	}
	s.mu.RLock()
	registry := s.usernameRegistry
	s.mu.RUnlock()
	var usernameMatches map[int64]int
	if registry != nil {
		usernameMatches = registry.activeUsernameMatches(query, domain.PeerTypeUser)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	users := make([]domain.User, 0)
	for _, u := range s.byID {
		if u.ID == currentUserID || u.Deleted {
			continue
		}
		_, usernameMatch := usernameMatches[u.ID]
		if usernameMatch || userMatchesSearch(u, query, phoneQuery) {
			users = append(users, u)
		}
	}
	sort.SliceStable(users, func(i, j int) bool {
		return users[i].ID < users[j].ID
	})
	if len(users) > limit {
		users = users[:limit]
	}
	return domain.UserSearchResult{Results: users}, nil
}

func (s *UserStore) UpdateUsername(ctx context.Context, userID int64, username string) (domain.User, error) {
	username = strings.TrimSpace(strings.TrimPrefix(username, "@"))
	usernameLower := strings.ToLower(username)
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.User{}, domain.ErrUsernameNotOccupied
	}
	if usernameLower != "" {
		for id, existing := range s.byID {
			if id != userID && strings.ToLower(existing.Username) == usernameLower {
				return domain.User{}, domain.ErrUsernameOccupied
			}
		}
	}
	if s.usernameRegistry != nil {
		if _, err := s.usernameRegistry.SetEditableUsername(ctx, domain.Peer{Type: domain.PeerTypeUser, ID: userID}, username); err != nil {
			return domain.User{}, err
		}
	}
	u.Username = username
	s.byID[userID] = u
	return u, nil
}

func (s *UserStore) UpdatePhone(_ context.Context, userID int64, phone string) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.User{}, domain.ErrUserNotFound
	}
	for id, existing := range s.byID {
		if id != userID && !existing.Deleted && existing.Phone == phone {
			return domain.User{}, domain.ErrPhoneNumberOccupied
		}
	}
	u.Phone = phone
	s.byID[userID] = u
	return u, nil
}

func (s *UserStore) UpdateProfile(_ context.Context, userID int64, firstName, lastName, about string) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.User{}, domain.ErrUsernameNotOccupied
	}
	u.FirstName = firstName
	u.LastName = lastName
	u.About = about
	s.byID[userID] = u
	return u, nil
}

func (s *UserStore) UpdateBirthday(_ context.Context, userID int64, birthday domain.Birthday) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.User{}, domain.ErrUserNotFound
	}
	u.Birthday = birthday
	s.byID[userID] = u
	return u, nil
}

func (s *UserStore) UpdatePersonalChannel(_ context.Context, userID int64, channelID int64) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.User{}, domain.ErrUserNotFound
	}
	u.PersonalChannelID = channelID
	s.byID[userID] = u
	return u, nil
}

// bumpBotInfoVersion 递增 bot 的 bot_info_version（仅 bot 行），返回新值。供同包
// BotStore 元数据更新调用，与 postgres 的事务内 bump 对齐。
func (s *UserStore) bumpBotInfoVersion(userID int64) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted || !u.Bot {
		return 0, false
	}
	u.BotInfoVersion++
	s.byID[userID] = u
	return u.BotInfoVersion, true
}

// updateBotProfile 部分更新 bot 的 first_name/about（setBotInfo 的 name/about）。
func (s *UserStore) updateBotProfile(userID int64, setName bool, name string, setAbout bool, about string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted || !u.Bot {
		return false
	}
	if setName {
		u.FirstName = name
	}
	if setAbout {
		u.About = about
	}
	s.byID[userID] = u
	return true
}

// SetPremiumUntil 把会员到期时间设为绝对 Unix 秒（0 = 清除会员）。
func (s *UserStore) SetPremiumUntil(_ context.Context, userID int64, until int) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.User{}, domain.ErrUserNotFound
	}
	if until < 0 {
		until = 0
	}
	u.PremiumUntil = until
	s.byID[userID] = u
	return u, nil
}

// SetVerified 设置/取消用户认证标记。
func (s *UserStore) SetVerified(_ context.Context, userID int64, verified bool) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.User{}, domain.ErrUserNotFound
	}
	u.Verified = verified
	s.byID[userID] = u
	return u, nil
}

// SetSupport 设置/取消用户的 support 标记（与 postgres 语义一致）。
func (s *UserStore) SetSupport(_ context.Context, userID int64, support bool) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.User{}, domain.ErrUserNotFound
	}
	u.Support = support
	s.byID[userID] = u
	return u, nil
}

// ServiceAccount читает флаг service_account (миграция 0200): служебные
// аккаунты и боты — им нельзя дарить подарки (USER_GIFT_UNAVAILABLE /
// PEER_ID_INVALID), но сами они дарят свободно. Флаг не связан с support.
func (s *UserStore) ServiceAccount(_ context.Context, userID int64) (bool, error) {
	if userID <= 0 {
		return false, nil
	}
	s.mu.RLock()
	if service, ok := s.serviceAccounts[userID]; ok {
		s.mu.RUnlock()
		return service, nil
	}
	s.mu.RUnlock()
	// Встроенные служебные ряды (777000, BotFather, боты) — service accounts
	// по умолчанию, как в postgres-миграции 0200; явное значение из карты
	// (операторский путь) имеет приоритет.
	_, isSystem := domain.SystemUserByID(userID)
	return isSystem, nil
}

// SetServiceAccount выставляет/снимает флаг service_account. Неизвестный или
// удалённый id = domain.ErrUserNotFound.
func (s *UserStore) SetServiceAccount(_ context.Context, userID int64, service bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.ErrUserNotFound
	}
	if s.serviceAccounts == nil {
		s.serviceAccounts = make(map[int64]bool)
	}
	s.serviceAccounts[userID] = service
	return nil
}

// Factchecker читает флаг factchecker (миграция 0214, раунд 64): право
// управлять факт-чеками постов каналов. Ботам дополнительно требуется
// service_account — правило в users.CanEditFactChecks.
func (s *UserStore) Factchecker(_ context.Context, userID int64) (bool, error) {
	if userID <= 0 {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.factcheckers[userID], nil
}

// SetFactchecker выставляет/снимает флаг factchecker. Неизвестный или
// удалённый id = domain.ErrUserNotFound.
func (s *UserStore) SetFactchecker(_ context.Context, userID int64, factchecker bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.ErrUserNotFound
	}
	if s.factcheckers == nil {
		s.factcheckers = make(map[int64]bool)
	}
	s.factcheckers[userID] = factchecker
	return nil
}

// SMSJobsAvailable читает флаг участия в peer-to-peer login program
// (миграция 0216, раунд 65). Отсутствие записи = false, как у postgres.
func (s *UserStore) SMSJobsAvailable(_ context.Context, userID int64) (bool, error) {
	if userID <= 0 {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.smsjobsAvailable[userID], nil
}

// SetSMSJobsAvailable выставляет/снимает флаг участия в peer-to-peer login
// program. Неизвестный или удалённый id = domain.ErrUserNotFound.
func (s *UserStore) SetSMSJobsAvailable(_ context.Context, userID int64, available bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.ErrUserNotFound
	}
	if s.smsjobsAvailable == nil {
		s.smsjobsAvailable = make(map[int64]bool)
	}
	s.smsjobsAvailable[userID] = available
	return nil
}

// PhoneNumberBanned читает флаг phone_number_banned (миграция 0219, раунд 68):
// вход по номеру телефона заблокирован (заморозка с «заблокировать логин»,
// PHONE_NUMBER_BANNED при auth.sendCode/auth.signIn). Отсутствие записи = false.
func (s *UserStore) PhoneNumberBanned(_ context.Context, userID int64) (bool, error) {
	if userID <= 0 {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.phoneBanned[userID], nil
}

// PhoneNumberBannedByPhone — тот же флаг по номеру телефона (auth-путь до
// авторизации). Пустой/неизвестный номер = false.
func (s *UserStore) PhoneNumberBannedByPhone(_ context.Context, phone string) (bool, error) {
	if phone == "" {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for id, banned := range s.phoneBanned {
		if !banned {
			continue
		}
		if u, ok := s.byID[id]; ok && u.Phone == phone {
			return true, nil
		}
	}
	return false, nil
}

// SetPhoneNumberBanned выставляет/снимает блокировку входа по номеру.
// Неизвестный или удалённый id = domain.ErrUserNotFound.
func (s *UserStore) SetPhoneNumberBanned(_ context.Context, userID int64, banned bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.ErrUserNotFound
	}
	if s.phoneBanned == nil {
		s.phoneBanned = make(map[int64]bool)
	}
	s.phoneBanned[userID] = banned
	return nil
}

// UsernameBanned читает флаг username_banned (миграция 0220, раунд 70):
// юзернейм удалённого аккаунта зарезервирован. Отсутствие записи = false.
func (s *UserStore) UsernameBanned(_ context.Context, userID int64) (bool, error) {
	if userID <= 0 {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.usernameBanned[userID], nil
}

// SetUsernameBanned выставляет/снимает резервирование юзернейма.
// Неизвестный id = domain.ErrUserNotFound.
func (s *UserStore) SetUsernameBanned(_ context.Context, userID int64, banned bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byID[userID]; !ok {
		return domain.ErrUserNotFound
	}
	if s.usernameBanned == nil {
		s.usernameBanned = make(map[int64]bool)
	}
	s.usernameBanned[userID] = banned
	return nil
}

// HasPrivateChatEver — память не ведёт отдельную историю чатов в UserStore
// (сообщения живут в MessageStore, диалоги в DialogStore), поэтому правило
// «знакомства бота» здесь fail-open: считается, что чат был. Точное поведение
// даёт PostgreSQL; RPC-тесты правила знакомства подставляют собственную
// заглушку GiftActorRulesStore.
func (s *UserStore) HasPrivateChatEver(_ context.Context, a, b int64) (bool, error) {
	return a > 0 && b > 0 && a != b, nil
}

// SetScamFake 设置/取消用户的 scam 与 fake 标记（与 postgres 语义一致）。
func (s *UserStore) SetScamFake(_ context.Context, userID int64, scam, fake bool) (domain.User, error) {
	if scam && fake {
		return domain.User{}, domain.ErrPeerModerationFlagsInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.User{}, domain.ErrUserNotFound
	}
	u.Scam = scam
	u.Fake = fake
	s.byID[userID] = u
	return u, nil
}

// SweepExpiredPremium 清空到期会员行并返回清理后的用户（与 postgres 语义一致）。
func (s *UserStore) SweepExpiredPremium(_ context.Context, now int64, limit int) ([]domain.User, error) {
	if limit <= 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.User, 0)
	for id, u := range s.byID {
		if u.Deleted || u.PremiumUntil <= 0 || int64(u.PremiumUntil) > now {
			continue
		}
		u.PremiumUntil = 0
		s.byID[id] = u
		out = append(out, u)
		if len(out) >= limit {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// UpdateEmojiStatus 更新用户自定义 emoji status（零值表示清除）。
func (s *UserStore) UpdateEmojiStatus(_ context.Context, userID int64, status domain.UserEmojiStatus) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.User{}, domain.ErrUserNotFound
	}
	if !status.Valid() {
		return domain.User{}, domain.ErrStarGiftCollectibleInvalid
	}
	u.EmojiStatusDocumentID = status.DocumentID
	u.EmojiStatusUntil = status.Until
	u.EmojiStatusCollectible = status.Collectible
	s.byID[userID] = u
	return u, nil
}

func (s *UserStore) UpdateColor(_ context.Context, userID int64, forProfile bool, color domain.PeerColor) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.User{}, domain.ErrUserNotFound
	}
	if forProfile {
		// Официальное правило: коллекционные палитры — только для цвета
		// сообщений; профильные фоны идут через emoji status.
		if !color.Collectible.Empty() {
			return domain.User{}, domain.ErrStarGiftCollectibleInvalid
		}
		u.ProfileColor = color
	} else {
		u.Color = color
	}
	s.byID[userID] = u
	return u, nil
}

func (s *UserStore) UpdateLastSeen(_ context.Context, userID int64, lastSeenAt int) error {
	if lastSeenAt <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok || u.Deleted {
		return domain.ErrUsernameNotOccupied
	}
	if lastSeenAt > u.LastSeenAt {
		u.LastSeenAt = lastSeenAt
		s.byID[userID] = u
	}
	return nil
}

func userMatchesSearch(u domain.User, query, phoneQuery string) bool {
	if phoneQuery != "" && strings.HasPrefix(u.Phone, phoneQuery) {
		return true
	}
	first := strings.ToLower(u.FirstName)
	last := strings.ToLower(u.LastName)
	username := strings.ToLower(u.Username)
	fullName := strings.TrimSpace(first + " " + last)
	return strings.Contains(first, query) ||
		strings.Contains(last, query) ||
		strings.Contains(fullName, query) ||
		strings.Contains(username, query)
}

func (s *UserStore) Create(_ context.Context, u domain.User) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	username := strings.ToLower(strings.TrimSpace(u.Username))
	if username != "" {
		for _, existing := range s.byID {
			if strings.ToLower(existing.Username) == username {
				return domain.User{}, domain.ErrUsernameOccupied
			}
		}
	}
	u.ID = s.nextID
	s.nextID++
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now().UTC()
	}
	s.byID[u.ID] = u
	return u, nil
}
