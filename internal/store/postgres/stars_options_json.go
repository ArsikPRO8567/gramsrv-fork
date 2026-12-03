package postgres

import (
	"encoding/json"
	"fmt"

	"telesrv/internal/domain"
)

// decodeStarsWinnersJSON разбирает winners_json (список вариантов победителей).
func decodeStarsWinnersJSON(data []byte) ([]domain.StarsGiveawayWinnersOption, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var out []domain.StarsGiveawayWinnersOption
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode stars winners json: %w", err)
	}
	return out, nil
}

// encodeStarsWinnersJSON сериализует варианты победителей; nil -> [].
func encodeStarsWinnersJSON(winners []domain.StarsGiveawayWinnersOption) ([]byte, error) {
	if winners == nil {
		winners = []domain.StarsGiveawayWinnersOption{}
	}
	data, err := json.Marshal(winners)
	if err != nil {
		return nil, fmt.Errorf("encode stars winners json: %w", err)
	}
	return data, nil
}
