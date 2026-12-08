package rpc

import (
	"errors"

	"github.com/iamxvbaba/td/bin"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"
)

// Официальная схема (corefork): stats.getBoostsStatus#693cd016 и
// stats.getBoostsList#0e8ffc98 возвращают premium.BoostsStatus /
// premium.BoostsList и по форме аргументов полностью совпадают с каноническими
// premium.getBoostsStatus#042f1f61 / premium.getBoostsList#60f67660.
// Библиотека td знает только premium-конструкторы, поэтому клиентский запрос
// адаптируется заменой конструктора: остальные байты (аргументы) идентичны и
// декодируются каноническим декодером как есть.
const (
	statsGetBoostsStatusWireID = uint32(0x693cd016)
	statsGetBoostsListWireID   = uint32(0x0e8ffc98)
)

// adaptStatsBoostsRPC rewrites the client-facing stats boosts constructors into
// their canonical premium.* equivalents. The handler result type is unchanged,
// so clients render the boosts tab — and, for admins, the prepaid giveaway
// list inside it — without any client-side special casing.
func adaptStatsBoostsRPC(view tlprofile.UnknownMethodView) (tlprofile.OutboundCall, bool, error) {
	if view.WireID() != statsGetBoostsStatusWireID && view.WireID() != statsGetBoostsListWireID {
		return tlprofile.OutboundCall{}, false, nil
	}
	raw, err := view.Buffer()
	if err != nil {
		return tlprofile.OutboundCall{}, true, err
	}
	if raw.Len() < 4 {
		return tlprofile.OutboundCall{}, true, errors.New("rpc: stats boosts rewrite truncated request")
	}
	canonical := &bin.Buffer{Buf: append([]byte(nil), raw.Buf...)}
	var canonicalID uint32
	switch view.WireID() {
	case statsGetBoostsStatusWireID:
		canonicalID = tg.PremiumGetBoostsStatusRequestTypeID
	case statsGetBoostsListWireID:
		canonicalID = tg.PremiumGetBoostsListRequestTypeID
	}
	// Конструктор TL кодируется little-endian; перезаписываем первые 4 байта.
	canonical.Buf[0] = byte(canonicalID)
	canonical.Buf[1] = byte(canonicalID >> 8)
	canonical.Buf[2] = byte(canonicalID >> 16)
	canonical.Buf[3] = byte(canonicalID >> 24)
	outbound, err := view.AdaptCanonical(canonical)
	if err != nil {
		return tlprofile.OutboundCall{}, true, err
	}
	return outbound, true, nil
}
