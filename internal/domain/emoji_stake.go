package domain

import (
        "context"
        "errors"
        "fmt"
)

// Раунд 55: игра «Emoji Stake» — кости с ставками в TON в диалоге со
// служебным аккаунтом 777000. Схема Layer 221:
//
//      messages.getEmojiGameInfo#fb7e8ca7 = messages.EmojiGameInfo;
//      messages.emojiGameDiceInfo#44e56023 flags:# game_hash:string prev_stake:long
//        current_streak:int params:Vector<int> plays_left:flags.0?int;
//      messages.emojiGameOutcome#da2ad647 seed:bytes stake_ton_amount:long
//        ton_amount:long;
//      inputMediaStakeDice#f3a9244a game_hash:string ton_amount:long
//        client_seed:bytes = InputMedia;
//
// Ставка: пользователь отправляет в диалог с 777000 сообщение с медиа
// inputMediaStakeDice (ставка в нанотонах). Сервер списывает ставку с
// TON-леджера игрока от имени 777000 (заголовок «Emoji Stake»), бросает
// кубик 1–6, начисляет выигрыш зачислением от имени 777000 и сохраняет
// сообщение с messageMediaDice{value, game_outcome}.

// EmojiStakeState — неизменяемое состояние игры одного игрока.
type EmojiStakeState struct {
        UserID        int64  `json:"user_id"`
        GameHash      string `json:"game_hash"`       // текущий hash раунда (ротация после каждой ставки)
        PrevStake     int64  `json:"prev_stake"`      // предыдущая ставка, нанотоны
        CurrentStreak int    `json:"current_streak"`  // серия победных бросков подряд
        UpdatedAt     int    `json:"updated_at"`      // unix секунды последнего изменения
}

// EmojiStakeSettle — атомарная команда одного раунда: списание ставки,
// начисление выигрыша (если есть) и ротация состояния. Date — unix секунды;
// публичные transaction_id строк леджера генерируются хранилищем и
// возвращаются в результате.
type EmojiStakeSettle struct {
        UserID              int64
        StakeNanoton        int64
        PayoutNanoton       int64
        DiceValue           int
        ClientSeed          []byte
        ServerSeed          []byte
        Reason              StarsTransactionReason
        Title               string
        Date                int
}

// EmojiStakeResult — итог раунда после записи.
type EmojiStakeResult struct {
        State      EmojiStakeState
        PayoutNanoton int64
        DebitID    string
        CreditID   string
}

// Границы ставки. Минимум 0.01 TON (не создаёт мусорных микро-сумм в леджере),
// максимум 100 TON за один бросок (потолок и для админ-выдачи ниже).
const (
        MinEmojiStakeNanoton   int64 = 10_000_000
        MaxEmojiStakeNanoton   int64 = 100_000_000_000
        maxEmojiStakeGameHashLen     = 128
)

// DiceStakeParams — вектор params для messages.emojiGameDiceInfo: выплата в
// промилле ставки (‰, 1000 = возврат 1.0×). Раунд 56: таблица приведена к
// эталону оригинального сервера — ровно СЕМЬ значений, иначе клиентский
// StakedDiceSheet (if info.params.size() == 7) не рисует таблицу
// «Результаты и выигрыши» вовсе и игрок не видит множители:
//
//      1 → 0‰ (x0), 2 → 300‰ (x0.3), 3 → 600‰ (x0.6), 4 → 1300‰ (x1.3),
//      5 → 1600‰ (x1.6), 6 → 2000‰ (x2.0), «три кубика» → 7000‰ (x7.0).
//
// Седьмое значение в броске одного кубика недостижимо (🎲 даёт 1..6) и
// существует только для отображения в таблице клиента. Единственный
// источник истины и для клиента (params), и для сервера.
func DiceStakeParams() []int { return []int{0, 300, 600, 1300, 1600, 2000, 7000} }

// DiceStakePayout возвращает выплату (нанотоны, включая возврат ставки) для
// значения кубика value 1..6 по DiceStakeParams.
func DiceStakePayout(stakeNanoton int64, value int) int64 {
        if stakeNanoton <= 0 || value < 1 || value > 6 {
                return 0
        }
        permille := DiceStakeParams()[value-1]
        if permille <= 0 {
                return 0
        }
        return stakeNanoton * int64(permille) / 1000
}

// DiceRollBounds — границы значения кубика 🎲 (messageMediaDice).
const (
        DiceRollMin = 1
        DiceRollMax = 6
)

// EmojiStake хранилище: состояние игры читается/пишется лениво, без
// предварительной регистрации игрока.
type EmojiStakeStore interface {
        // EmojiStakeState возвращает состояние игрока; false — игрок ещё не играл.
        EmojiStakeState(ctx context.Context, userID int64) (EmojiStakeState, bool, error)
        // EmojiStakeSettle атомарно проводит раунд: списание ставки (остаток
        // проверяется в транзакции), зачисление выигрыша и ротацию game_hash.
        EmojiStakeSettle(ctx context.Context, req EmojiStakeSettle) (EmojiStakeResult, error)
}

var (
        // ErrEmojiStakeInvalid — битая команда раунда (hash/сумма/кубик).
        ErrEmojiStakeInvalid = errors.New("emoji_stake: invalid round")
        // ErrEmojiStakeInsufficient — недостаточно TON для ставки (маппится в
        // BALANCE_TOO_LOW, как и остальные дебеты леджера).
        ErrEmojiStakeInsufficient = errors.New("emoji_stake: insufficient balance")
)
// ValidateEmojiStakeGameHash проверяет форму game_hash от клиента.
func ValidateEmojiStakeGameHash(hash string) error {
        if hash == "" || len(hash) > maxEmojiStakeGameHashLen {
                return fmt.Errorf("%w: game_hash", ErrEmojiStakeInvalid)
        }
        return nil
}
