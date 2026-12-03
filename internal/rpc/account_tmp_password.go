package rpc

import (
        "context"
        "crypto/rand"
        "time"

        "github.com/iamxvbaba/td/tg"
)

// account.getTmpPassword / payments.getStarGiftWithdrawalUrl (Layer 232+) 的
// 临时密码令牌实现。官方语义：客户端先用 SRP 证明换取一个短周期随机串，
// 之后需要二次密码的操作（目前仅礼物提现）凭该串完成，不再重复 SRP。
// 令牌仅在内存中有效，重启后客户端重新走 account.getTmpPassword 即可。

// tmpPasswordEntry 是单个已签发令牌的属主与有效期。
type tmpPasswordEntry struct {
        userID    int64
        expiresAt time.Time
}

const (
        // tmpPasswordLen 是令牌字节数（256 bit 随机，够对抗枚举）。
        tmpPasswordLen = 32
        // tmpPasswordMinPeriod/tmpPasswordMaxPeriod 官方允许周期 60..86400 秒，
        // 服务器按此截断，绝不签发超范围令牌。
        tmpPasswordMinPeriod = 60
        tmpPasswordMaxPeriod = 86400
        // tmpPasswordMaxEntries 是内存上限；达到后先清扫过期，仍满则拒绝签发，
        // 避免 2FA 洪峰把进程内存打穿。
        tmpPasswordMaxEntries = 65536
)

// onAccountGetTmpPassword 校验 SRP 证明并签发临时密码令牌。
func (r *Router) onAccountGetTmpPassword(ctx context.Context, req *tg.AccountGetTmpPasswordRequest) (*tg.AccountTmpPassword, error) {
        if req == nil || r.deps.Account == nil {
                return nil, internalErr()
        }
        userID, _, err := r.currentUserID(ctx)
        if err != nil {
                return nil, internalErr()
        }
        if userID == 0 {
                return nil, authKeyUnregisteredErr()
        }
        if err := r.deps.Account.CheckPassword(ctx, userID, domainPasswordCheck(req.Password)); err != nil {
                return nil, passwordErr(err)
        }
        token, validUntil, err := r.issueTmpPassword(userID, req.Period)
        if err != nil {
                return nil, err
        }
        return &tg.AccountTmpPassword{TmpPassword: token, ValidUntil: validUntil}, nil
}

// issueTmpPassword 生成令牌并入库，返回令牌与绝对有效期（unix 秒）。
func (r *Router) issueTmpPassword(userID int64, period int) ([]byte, int, error) {
        if period < tmpPasswordMinPeriod {
                period = tmpPasswordMinPeriod
        }
        if period > tmpPasswordMaxPeriod {
                period = tmpPasswordMaxPeriod
        }
        now := r.clock.Now()
        r.sweepTmpPasswords(now)
        if size := tmpPasswordMapSize(&r.tmpPasswords); size >= tmpPasswordMaxEntries {
                return nil, 0, internalErr()
        }
        token := make([]byte, tmpPasswordLen)
        if _, err := rand.Read(token); err != nil {
                return nil, 0, internalErr()
        }
        expiresAt := now.Add(time.Duration(period) * time.Second)
        r.tmpPasswords.Store(string(token), tmpPasswordEntry{userID: userID, expiresAt: expiresAt})
        return token, int(expiresAt.Unix()), nil
}

// consumeTmpPassword 校验令牌：存在、未过期、属主匹配。令牌在有效期内可复用
// （与官方行为一致），过期条目惰性清理。
func (r *Router) consumeTmpPassword(userID int64, token []byte) bool {
        if len(token) != tmpPasswordLen {
                return false
        }
        value, ok := r.tmpPasswords.Load(string(token))
        if !ok {
                return false
        }
        entry, ok := value.(tmpPasswordEntry)
        if !ok || entry.userID != userID || r.clock.Now().After(entry.expiresAt) {
                if !ok || r.clock.Now().After(entry.expiresAt) {
                        r.tmpPasswords.Delete(string(token))
                }
                return false
        }
        return true
}

// sweepTmpPasswords 清理过期令牌；仅在签发路径调用，频率受 getTmpPassword 限流。
func (r *Router) sweepTmpPasswords(now time.Time) {
        r.tmpPasswords.Range(func(key, value any) bool {
                entry, ok := value.(tmpPasswordEntry)
                if ok && now.After(entry.expiresAt) {
                        r.tmpPasswords.Delete(key)
                }
                return true
        })
}

func tmpPasswordMapSize(m interface {
        Range(func(key, value any) bool)
}) int {
        size := 0
        m.Range(func(_, _ any) bool {
                size++
                return true
        })
        return size
}
