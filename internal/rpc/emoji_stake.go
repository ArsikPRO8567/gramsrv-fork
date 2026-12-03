package rpc

import (
	"context"
	"crypto/rand"
	"errors"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

// Раунд 55: игра «Emoji Stake» — кости со ставками в TON (Layer 221). Клиент
// запрашивает messages.getEmojiGameInfo (панель игры) и делает ставку
// messages.sendMedia с inputMediaStakeDice{game_hash, ton_amount,
// client_seed}. Сервер атомарно списывает ставку с TON-леджера игрока от
// имени 777000 (заголовок «Emoji Stake»), бросает кубик 1–6, зачисляет
// выигрыш от имени 777000 той же транзакцией и сохраняет сообщение с
// messageMediaDice{value, game_outcome: messages.emojiGameOutcome}.
//
// Раунд 56: бросать можно в ЛЮБОМ чате — сообщение-квитанция уходит в
// целевой чат (динамический peer), леджерные проводки по-прежнему идут
// между игроком и 777000 с заголовком «Emoji Stake». Боты бросать не могут
// (исключение — служебные аккаунты, проверка в onMessagesSendMedia).

// emojiStakeTitle — заголовок транзакций раунда в истории TON-баланса
// («списание и зачисление от имени 777000, с использованием заголовка
// "Emoji Stake"»).
const emojiStakeTitle = "Emoji Stake"

// emojiStakeDiceEmoticon — эмодзи кубика 🎲 (messageMediaDice).
const emojiStakeDiceEmoticon = "🎲"

// emojiStakeServerSeedLen — длина server seed раунда (bytes в game_outcome).
const emojiStakeServerSeedLen = 32

// emojiStakeInfo возвращает messages.emojiGameDiceInfo для игрока: hash
// раунда, предыдущая ставка, серия побед и параметры выплат (промилле по
// значениям кубика). plays_left не ограничен — флаг не выставляется.
func (r *Router) emojiStakeInfo(ctx context.Context, userID int64) (tg.MessagesEmojiGameInfoClass, error) {
	if r.deps.Gifts == nil {
		return &tg.MessagesEmojiGameUnavailable{}, nil
	}
	state, err := r.deps.Gifts.EmojiStakeGame(ctx, userID, int(r.clock.Now().Unix()))
	if err != nil {
		if errors.Is(err, domain.ErrStarGiftUnavailable) {
			// Деплой без durable леджера (memory/tests): игра недоступна,
			// как и остальные stargift-lifecycle функции.
			return &tg.MessagesEmojiGameUnavailable{}, nil
		}
		return nil, internalErr()
	}
	return &tg.MessagesEmojiGameDiceInfo{
		GameHash:      state.GameHash,
		PrevStake:     state.PrevStake,
		CurrentStreak: state.CurrentStreak,
		Params:        domain.DiceStakeParams(),
	}, nil
}

// onEmojiStakeDice проводит ставку: Settlement (списание + выигрыш) и запись
// сообщения-квитанции в целевой чат через полный private-send агрегат.
// Раунд 56: peer — любой чат из onMessagesSendMedia (медиа
// inputMediaStakeDice); раньше бросок был привязан к диалогу с 777000.
func (r *Router) onEmojiStakeDice(ctx context.Context, userID int64, peer domain.Peer, req *tg.MessagesSendMediaRequest, stake *tg.InputMediaStakeDice) (tg.UpdatesClass, error) {
	if r.deps.Gifts == nil {
		return nil, internalErr()
	}
	if stake == nil || domain.ValidateEmojiStakeGameHash(stake.GameHash) != nil {
		return nil, mediaInvalidErr()
	}
	if stake.TonAmount < domain.MinEmojiStakeNanoton || stake.TonAmount > domain.MaxEmojiStakeNanoton {
		return nil, mediaInvalidErr()
	}
	state, err := r.deps.Gifts.EmojiStakeGame(ctx, userID, int(r.clock.Now().Unix()))
	if err != nil {
		return nil, internalErr()
	}
	// hash раунда должен совпадать с выданным в getEmojiGameInfo: защита от
	// ставок по устаревшему/чужому состоянию (после каждого раунда hash
	// ротируется).
	if state.GameHash == "" || state.GameHash != stake.GameHash {
		return nil, emojiStakeRoundExpiredErr()
	}
	value, err := randomDiceValue(domain.DiceRollMax)
	if err != nil {
		return nil, internalErr()
	}
	payout := domain.DiceStakePayout(stake.TonAmount, value)
	serverSeed := make([]byte, emojiStakeServerSeedLen)
	if _, err := rand.Read(serverSeed); err != nil {
		return nil, internalErr()
	}
	now := int(r.clock.Now().Unix())
	settle, err := r.deps.Gifts.EmojiStakeSettle(ctx, domain.EmojiStakeSettle{
		UserID:        userID,
		StakeNanoton:  stake.TonAmount,
		PayoutNanoton: payout,
		DiceValue:     value,
		ClientSeed:    append([]byte(nil), stake.ClientSeed...),
		ServerSeed:    serverSeed,
		Reason:        domain.StarsReasonEmojiStake,
		Title:         emojiStakeTitle,
		Date:          now,
	})
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrEmojiStakeInsufficient):
			return nil, balanceTooLowErr()
		case errors.Is(err, domain.ErrEmojiStakeInvalid):
			return nil, mediaInvalidErr()
		default:
			return nil, internalErr()
		}
	}
	// Квитанция раунда: messageMediaDice{value, game_outcome} в диалоге с
	// 777000. Полный private-send агрегат обеспечивает echo + fan-out 777000
	// и совместимость с getHistory/difference.
	fingerprint, ferr := sendMediaIdempotencyFingerprint(req)
	if ferr != nil {
		fingerprint = nil
	}
	updates, _, err := r.sendOutgoing(ctx, userID, peer, outgoingSend{
		randomID:               req.RandomID,
		idempotencyFingerprint: fingerprint,
		message:                req.Message,
		entities:               req.Entities,
		media: &domain.MessageMedia{Kind: domain.MessageMediaKindDice, Dice: &domain.MessageDice{
			Emoticon:      emojiStakeDiceEmoticon,
			Value:         value,
			ServerSeed:    serverSeed,
			StakeNanoton:  stake.TonAmount,
			PayoutNanoton: payout,
		}},
		silent:       req.Silent,
		noforwards:   req.Noforwards,
		replyToInput: req.ReplyTo,
		clearDraft:   req.ClearDraft,
		effect:       req.Effect,
	})
	if err != nil {
		return nil, err
	}
	// Вне-PTS обновления: баланс TON после расчёта + свежее состояние игры
	// (новый game_hash раунда). pushUserUpdates идёт по всем сессиям игрока;
	// ошибка не влияет на результат.
	if balance, berr := r.deps.Gifts.TonBalance(ctx, userID); berr == nil {
		info := &tg.MessagesEmojiGameDiceInfo{
			GameHash:      settle.State.GameHash,
			PrevStake:     settle.State.PrevStake,
			CurrentStreak: settle.State.CurrentStreak,
			Params:        domain.DiceStakeParams(),
		}
		r.pushUserUpdates(ctx, userID, &tg.Updates{Updates: []tg.UpdateClass{
			&tg.UpdateStarsBalance{Balance: &tg.StarsTonAmount{Amount: balance}},
			&tg.UpdateEmojiGameInfo{Info: info},
		}, Date: now})
	}
	return updates, nil
}
