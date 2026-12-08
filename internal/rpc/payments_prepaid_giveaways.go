package rpc

import (
	"context"
	"errors"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"

	"telesrv/internal/domain"
)

// channelPrepaidGiveawayService is the optional Channels capability behind
// prepaid giveaways: the boosts-status listing, the operator-facing creation
// (admin console) and the atomic consume used by the launch RPC.
type channelPrepaidGiveawayService interface {
	CreateChannelPrepaidGiveaway(ctx context.Context, giveaway domain.ChannelPrepaidGiveaway) (domain.ChannelPrepaidGiveaway, error)
	OpenChannelPrepaidGiveaways(ctx context.Context, channelID int64) ([]domain.ChannelPrepaidGiveaway, error)
	ConsumeChannelPrepaidGiveaway(ctx context.Context, giveawayID, channelID, launchedBy int64, date int, giveawayMsgID int) (domain.ChannelPrepaidGiveaway, bool, error)
}

// registerPrepaidGiveaways wires payments.launchPrepaidGiveaway: a channel
// admin launches one giveaway that was already paid for (prepaidGiveaway /
// prepaidStarsGiveaway constructors rendered in the boosts tab of channel
// statistics). Launching consumes the prepaid row and posts the giveaway
// launch card into the boost peer, exactly like a direct purchase would.
func (r *Router) registerPrepaidGiveaways(d *tlprofile.Dispatcher) {
	registerRPC[*tg.PaymentsLaunchPrepaidGiveawayRequest](d, tlprofile.SemanticMethodPaymentsLaunchPrepaidGiveaway, func(ctx context.Context, req *tg.PaymentsLaunchPrepaidGiveawayRequest) (any, error) {
		return r.onPaymentsLaunchPrepaidGiveaway(ctx, req)
	})
}

func (r *Router) onPaymentsLaunchPrepaidGiveaway(ctx context.Context, req *tg.PaymentsLaunchPrepaidGiveawayRequest) (tg.UpdatesClass, error) {
	if req == nil || req.GiveawayID <= 0 {
		return nil, inputRequestInvalidErr()
	}
	if r.deps.Channels == nil {
		return nil, notImplementedErr()
	}
	userID, view, err := r.premiumBoostChannelView(ctx, req.Peer, true)
	if err != nil {
		return nil, err
	}
	channelID := view.Channel.ID
	service, ok := r.deps.Channels.(channelPrepaidGiveawayService)
	if !ok {
		return nil, notImplementedErr()
	}
	// purpose 参数参与投影（only_new_subscribers / winners_visible / countries /
	// prize description / until_date）；预付记录决定 months、stars、quantity 与
	// boosts。目的方与预付方不一致时以预付记录为准。
	var (
		onlyNew       bool
		winners       bool
		countries     []string
		prizeDesc     string
		untilDate     int
		additional    []domain.Peer
	)
	switch purpose := req.Purpose.(type) {
	case *tg.InputStorePaymentPremiumGiveaway:
		if purpose == nil {
			return nil, inputRequestInvalidErr()
		}
		onlyNew, winners = purpose.OnlyNewSubscribers, purpose.WinnersAreVisible
		countries, prizeDesc = append([]string(nil), purpose.CountriesISO2...), purpose.PrizeDescription
		untilDate = purpose.UntilDate
		if peers, ok := r.resolveGiveawayAdditionalPeers(ctx, purpose.AdditionalPeers); ok {
			additional = peers
		}
	case *tg.InputStorePaymentStarsGiveaway:
		if purpose == nil {
			return nil, inputRequestInvalidErr()
		}
		onlyNew, winners = purpose.OnlyNewSubscribers, purpose.WinnersAreVisible
		countries, prizeDesc = append([]string(nil), purpose.CountriesISO2...), purpose.PrizeDescription
		untilDate = purpose.UntilDate
		if peers, ok := r.resolveGiveawayAdditionalPeers(ctx, purpose.AdditionalPeers); ok {
			additional = peers
		}
	default:
		return nil, inputRequestInvalidErr()
	}
	now := int(r.clock.Now().Unix())
	if untilDate <= now {
		untilDate = now + 3*24*3600
	}

	prepaid, ok, err := r.consumePrepaidGiveaway(ctx, service, req.GiveawayID, channelID, userID, now, untilDate,
		onlyNew, winners, countries, prizeDesc, additional)
	if err != nil {
		if errors.Is(err, domain.ErrChannelInvalid) {
			return nil, tgerr.New(400, "GIVEAWAY_ID_INVALID")
		}
		return nil, internalErr()
	}
	if !ok {
		return nil, tgerr.New(400, "GIVEAWAY_ID_INVALID")
	}
	return r.launchPrepaidGiveawayUpdates(ctx, userID, channelID, prepaid), nil
}

// consumePrepaidGiveaway validates the prepaid row, posts the launch card and
// consumes the row in that order. If the card send fails the row stays open,
// so a retry cannot strand a paid giveaway without a message.
func (r *Router) consumePrepaidGiveaway(ctx context.Context, service channelPrepaidGiveawayService,
	giveawayID, channelID, launcherID int64, now, untilDate int,
	onlyNew, winners bool, countries []string, prizeDesc string, additional []domain.Peer,
) (domain.ChannelPrepaidGiveaway, bool, error) {
	open, err := service.OpenChannelPrepaidGiveaways(ctx, channelID)
	if err != nil {
		return domain.ChannelPrepaidGiveaway{}, false, err
	}
	var prepaid domain.ChannelPrepaidGiveaway
	found := false
	for _, row := range open {
		if row.ID == giveawayID {
			prepaid, found = row, true
			break
		}
	}
	if !found || !prepaid.Valid() {
		return domain.ChannelPrepaidGiveaway{}, false, nil
	}
	channels := make([]int64, 0, 1+len(additional))
	channels = append(channels, channelID)
	for _, peer := range additional {
		if peer.Type == domain.PeerTypeChannel && peer.ID != channelID {
			channels = append(channels, peer.ID)
		}
	}
	randomID := launchPrepaidGiveawayRandomID(launcherID, giveawayID)
	media := &domain.MessageGiveaway{
		OnlyNewSubscribers: onlyNew, WinnersAreVisible: winners,
		Channels: channels, CountriesISO2: countries, PrizeDescription: prizeDesc,
		Quantity: prepaid.Quantity, UntilDate: untilDate,
	}
	switch prepaid.Kind {
	case domain.PrepaidGiveawayKindPremium:
		media.Months = prepaid.Months
	case domain.PrepaidGiveawayKindStars:
		media.Stars = prepaid.Stars
	}
	sent, err := r.deps.Channels.SendMessage(ctx, launcherID, domain.SendChannelMessageRequest{
		UserID: launcherID, ChannelID: channelID,
		RandomID: randomID,
		Media:    &domain.MessageMedia{Kind: domain.MessageMediaKindGiveaway, Giveaway: media},
		Date:     now,
	})
	if err != nil {
		return domain.ChannelPrepaidGiveaway{}, false, err
	}
	consumed, ok, err := service.ConsumeChannelPrepaidGiveaway(ctx, giveawayID, channelID, launcherID, now, sent.Message.ID)
	if err != nil || !ok {
		return domain.ChannelPrepaidGiveaway{}, false, err
	}
	return consumed, true, nil
}

// resolveGiveawayAdditionalPeers projects input peers into domain peers,
// dropping anything unusable instead of failing the whole launch.
func (r *Router) resolveGiveawayAdditionalPeers(ctx context.Context, inputs []tg.InputPeerClass) ([]domain.Peer, bool) {
	if len(inputs) == 0 {
		return nil, false
	}
	peers := make([]domain.Peer, 0, len(inputs))
	for _, input := range inputs {
		resolved, ok := r.domainPeerFromInputPeerLoose(ctx, input)
		if ok && resolved.ID > 0 {
			peers = append(peers, resolved)
		}
	}
	if len(peers) == 0 {
		return nil, false
	}
	return peers, true
}

// domainPeerFromInputPeerLoose resolves a peer without viewer consent checks;
// giveaway additional channels are public chat references only.
func (r *Router) domainPeerFromInputPeerLoose(ctx context.Context, input tg.InputPeerClass) (domain.Peer, bool) {
	switch p := input.(type) {
	case *tg.InputPeerChannel:
		return domain.Peer{Type: domain.PeerTypeChannel, ID: p.ChannelID}, p.ChannelID > 0
	case *tg.InputPeerUser:
		return domain.Peer{Type: domain.PeerTypeUser, ID: p.UserID}, p.UserID > 0
	default:
		return domain.Peer{}, false
	}
}

// launchPrepaidGiveawayUpdates mirrors the updates shape clients accept after
// a giveaway launch: channel-level updates with the launching admin as user.
func (r *Router) launchPrepaidGiveawayUpdates(ctx context.Context, launcherID, channelID int64, prepaid domain.ChannelPrepaidGiveaway) tg.UpdatesClass {
	user, found, err := r.deps.Users.ByID(ctx, launcherID, launcherID)
	if err != nil || !found {
		user = domain.User{}
	}
	chats := []tg.ChatClass{}
	if view, viewErr := r.deps.Channels.GetChannel(ctx, launcherID, channelID); viewErr == nil {
		chats = tgChannels(launcherID, []domain.Channel{view.Channel})
	}
	return &tg.Updates{
		Updates: []tg.UpdateClass{},
		Users:   tgUsersForViewer(launcherID, []domain.User{user}),
		Chats:   chats,
		Date:    int(r.clock.Now().Unix()),
	}
}

func launchPrepaidGiveawayRandomID(launcherID, giveawayID int64) int64 {
	return (launcherID*1000003 + giveawayID*7919) | (1 << 61)
}

// tgPrepaidGiveaways projects open prepaid rows into the two official
// constructors: premium rows render prepaidGiveaway (months), stars rows
// render prepaidStarsGiveaway (stars + boosts). Quantity and date are shared.
func tgPrepaidGiveaways(rows []domain.ChannelPrepaidGiveaway) []tg.PrepaidGiveawayClass {
	if len(rows) == 0 {
		return nil
	}
	out := make([]tg.PrepaidGiveawayClass, 0, len(rows))
	for _, row := range rows {
		switch row.Kind {
		case domain.PrepaidGiveawayKindPremium:
			out = append(out, &tg.PrepaidGiveaway{
				ID: row.ID, Months: row.Months, Quantity: row.Quantity, Date: row.Date,
			})
		case domain.PrepaidGiveawayKindStars:
			out = append(out, &tg.PrepaidStarsGiveaway{
				ID: row.ID, Stars: row.Stars, Quantity: row.Quantity, Boosts: row.Boosts, Date: row.Date,
			})
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
