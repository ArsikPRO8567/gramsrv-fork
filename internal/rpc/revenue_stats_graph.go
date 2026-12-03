package rpc

import (
        "context"
        "fmt"
        "strings"
        "time"

        "github.com/iamxvbaba/td/tg"

        "telesrv/internal/domain"
)

// payments.getStarsRevenueStats выручка: дневные серии из леджера + statsGraph JSON.
//
// Контракт JSON зафиксирован клиентским парсером (DrKLO ChartData /
// StackBarChartData) и проверен на экране монетизации:
//
//      columns: [["x", ms...], ["y0", v...]] — x в миллисекундах суток, y0 для
//               ton=true в нанотонах, для ton=false в звёздах (обе — int64);
//      colors:  {"y0": "blue#54bbf1"} — до '#': суффикс theme-key
//               (statisticChartLine_<name>), после — цвет светлой темы. Клиент
//               красит TON-график («Вознаграждение за рекламу») именно по этому
//               полю: без colors линия падает в чёрный, а светло-жёлтый цвет —
//               признак чужой палитры. Звёздный график клиент перекрашивает в
//               key_statisticChartLine_golden принудительно, поэтому цвет в JSON
//               там косметический;
//      names:   {"y0": ...} — имя линии в тултипе. Раунд 54: "Revenue" — официальный
//               клиент собирает подпись строки тултипа как «%s in Stars»/
//               «%s in TON» (ChartInXTR/ChartInTON), поэтому "Stars"/"TON" давали
//               дубли «Stars in Stars»/«TON in TON»; "Revenue" даёт осмысленную
//               подпись «Revenue in Stars» без дублей локализации.
//      yTickFormatter / yTooltipFormatter: строка, содержащая "TON" (или валюту
//               звёзд) — включает денежные форматтеры оси и тултипа; без неё
//               клиент печатает «сырые» int64.
//
//      Раунд 56 (локализация валюты в тултипе): клиентский ChartData читает
//      ВСЕ ЧЕТЫРЕ ключа форматтеров внутри одного try-блока:
//
//          try {
//              xTickFormatter  = getFormatter(json.getString("xTickFormatter"));
//              yTickFormatter  = getFormatter(json.getString("yTickFormatter"));
//              xTooltipFormatter = getFormatter(json.getString("xTooltipFormatter"));
//              yTooltipFormatter = getFormatter(json.getString("yTooltipFormatter"));
//          } catch (Exception ignore) {}
//
//      JSONObject.getString(key) бросает JSONException, если ключа нет, —
//      исключение прерывает весь блок, и yTickFormatter/yTooltipFormatter
//      остаются нулями, даже когда они заданы в JSON. Ровно это происходило
//      с графиком «Полученные звёзды»: при нажатии на столбец клиент рисовал
//      тултип «Revenue 1,00M» сырым числом без строки «Поступления в USD
//      ≈$X» и без звёздных подписей оси. Поэтому в JSON обязательны все
//      четыре ключа: ось X не требует денежного форматтера — там достаточно
//      любой строки без подстрок "TON"/"XTR" (getFormatter вернёт 0).
//
// revenue_graph — обязательное поле конструктора
// payments.starsRevenueStats#6c207376: Encoder падает с
// "field revenue_graph is nil" и весь RPC публикуется как INTERNAL, поэтому
// пустые данные дают нулевую 30-дневную серию, а не statsGraphError
// (statsGraphError клиент парсит в «графика нет» — StatisticActivity
// createViewData возвращает null, секция не рисуется вовсе).

const (
        // revenueStatsWindowDays — число дневных столбцов в серии (последний —
        // текущие UTC-сутки).
        revenueStatsWindowDays = 30
        // revenueStatsMaxRowsScan — потолок прочитанных строк леджера за один
        // запрос статистики (keyset-пагинация новее → старше).
        revenueStatsMaxRowsScan = 2000
        // revenueStatsTonUsdRate — курс GRAM→USD для usd_rate и конверсий «≈$».
        // GRAM ≈ $1: ровно такое соотношение видно на эталонном экране
        // официального сервера (1.80 GRAM ≈ 1.80 $).
        revenueStatsTonUsdRate = 1.0
        // revenueStatsStarsUsdRate — классический курс Telegram Stars.
        revenueStatsStarsUsdRate = 0.013
)

// revenueStatsStartDay возвращает номер UTC-суток начала 30-дневного окна.
func revenueStatsStartDay(nowUnix int64) int64 {
        return nowUnix/86400 - (revenueStatsWindowDays - 1)
}

// revenueStatsGraph строит statsGraph#8ea464b6 с дневной серией.
func revenueStatsGraph(series []int64, startDay int64, ton bool) *tg.StatsGraph {
        color := "gold#f5a623"
        formatter := "XTR"
        name := "Revenue"
        if ton {
                color = "blue#54bbf1"
                formatter = "TON"
        }
        var b strings.Builder
        b.WriteString(`{"columns":[["x"`)
        dayUnix := startDay * 86400
        for i := 0; i < len(series); i++ {
                fmt.Fprintf(&b, ",%d", dayUnix*1000)
                dayUnix += 86400
        }
        b.WriteString(`],["y0"`)
        for _, v := range series {
                fmt.Fprintf(&b, ",%d", v)
        }
        b.WriteString(`]],"names":{"y0":"`)
        b.WriteString(name)
        b.WriteString(`"},"colors":{"y0":"`)
        b.WriteString(color)
        // Раунд 56: ВСЕ ЧЕТЫРЕ ключа форматтеров обязательны — клиентский парсер
        // читает их одним try-блоком, и отсутствие любого из них (getString
        // бросает JSONException) обнуляет и денежные форматтеры оси/тултипа.
        // "day" не содержит "TON"/"XTR", поэтому getFormatter даёт для оси X
        // нейтральный форматтер 0 (даты рендерятся daysLookup'ом).
        b.WriteString(`"},"xTickFormatter":"day","xTooltipFormatter":"day","yTickFormatter":"`)
        b.WriteString(formatter)
        b.WriteString(`","yTooltipFormatter":"`)
        b.WriteString(formatter)
        b.WriteString(`"}`)
        return &tg.StatsGraph{JSON: tg.DataJSON{Data: b.String()}}
}

// revenueStatsTopHoursGraph строит почасовой график «Ad impressions»
// (top_hours_graph из payments.starsRevenueStats). Контракт проверен по клиенту:
// x — часы 0..23 шагом 1 (ChartData при timeStep==1 рендерит подписи
// "%02d:00"), значения — целые суммы; formatter'ы не задаются — ось печатает
// числа как есть, тултип показывает имя линии. Без этого графика клиент не
// рисует секцию «Ad impressions» на вкладке монетизации канала и в BotStarsActivity
// (TON-режим): createViewData(nil) возвращает null и секция не добавляется.
func revenueStatsTopHoursGraph(hourly []int64) *tg.StatsGraph {
        if len(hourly) != 24 {
                hourly = make([]int64, 24)
        }
        var b strings.Builder
        b.WriteString(`{"columns":[["x"`)
        for hour := 0; hour < 24; hour++ {
                fmt.Fprintf(&b, ",%d", hour)
        }
        b.WriteString(`],["y0"`)
        for _, v := range hourly {
                fmt.Fprintf(&b, ",%d", v)
        }
        b.WriteString(`]],"names":{"y0":"Impressions"},"colors":{"y0":"blue#54bbf1"}}`)
        return &tg.StatsGraph{JSON: tg.DataJSON{Data: b.String()}}
}

// revenueStatsPayload собирает итоговый payments.starsRevenueStats. Семантика
// статуса — по раунду 47 (восстановлено в раунде 54: перепись «server fixes 12»
// приравняла все три поля к балансу):
//   - CurrentBalance — текущий баланс леджера нужного типа (starsAmount против
//     starsTonAmount — по этому типу клиент тоже отличает валюту);
//   - OverallRevenue — валовые поступления за всё время («Всего поступлений»);
//   - AvailableBalance — 0: внешней выплаты нет (WithdrawalEnabled снят).
// Для ton=true дополнительно отдаётся top_hours_graph («Ad impressions») —
// без него клиент не рисует почасовую секцию (ChannelMonetizationLayout /
// BotStarsActivity TYPE_TON).
func revenueStatsPayload(balance int64, overall int64, series revenueSeries, startDay int64, ton bool) *tg.PaymentsStarsRevenueStats {
        amount := tg.StarsAmountClass(&tg.StarsAmount{Amount: balance})
        available := tg.StarsAmountClass(&tg.StarsAmount{})
        usdRate := revenueStatsStarsUsdRate
        if ton {
                amount = &tg.StarsTonAmount{Amount: balance}
                available = &tg.StarsTonAmount{}
                usdRate = revenueStatsTonUsdRate
        }
        out := &tg.PaymentsStarsRevenueStats{
                RevenueGraph: revenueStatsGraph(series.daily, startDay, ton),
                Status: tg.StarsRevenueStatus{
                        CurrentBalance:   amount,
                        AvailableBalance: available,
                        OverallRevenue:   overallAmount(overall, balance, ton),
                },
                UsdRate: usdRate,
        }
        if ton {
                out.SetTopHoursGraph(revenueStatsTopHoursGraph(series.hourly))
        }
        return out
}

// overallAmount — валовые поступления с fallback на баланс: сторы без
// TotalReceived возвращают 0, а нулевое «Всего поступлений» при ненулевом
// балансе путает экран статистики.
func overallAmount(overall, balance int64, ton bool) tg.StarsAmountClass {
        if overall < balance {
                overall = balance
        }
        if ton {
                return &tg.StarsTonAmount{Amount: overall}
        }
        return &tg.StarsAmount{Amount: overall}
}

// revenueSeries — дневная (revenueStatsWindowDays bucket'ов) и почасовая
// (24 bucket'а 0..23 UTC) агрегации кредитов леджера за одно сканирование.
type revenueSeries struct {
        daily  []int64
        hourly []int64
}

// revenueLedgerPage — одна страница любого леджера выручки в терминах
// агрегатора: значения суммы и даты плюс keyset-курсор.
type revenueLedgerPage[T any] struct {
        Transactions []T
        NextOffset   string
        Amount       func(T) int64
        Date         func(T) int
}

// collectRevenueSeries агрегирует кредиты леджера за одно keyset-сканирование:
// по UTC-суткам окна (daily) и по часу суток UTC (hourly, 0..23 — контракт
// top_hours_graph клиента). Пагинация keyset идёт новее → старше; чтение
// останавливается, как только страница целиком ушла старше окна, курсор
// кончился или исчерпан потолок строк. Дебеты (Amount <= 0) не влияют на
// выручку — она накопительная.
func collectRevenueSeries[T any](ctx context.Context, fetch func(domain.StarsTransactionQuery) (revenueLedgerPage[T], error), startDay int64) (revenueSeries, error) {
        series := revenueSeries{daily: make([]int64, revenueStatsWindowDays), hourly: make([]int64, 24)}
        query := domain.StarsTransactionQuery{Limit: domain.MaxStarsTransactionsLimit}
        scanned := 0
        for {
                page, err := fetch(query)
                if err != nil {
                        return revenueSeries{}, err
                }
                if len(page.Transactions) == 0 {
                        break
                }
                for _, txn := range page.Transactions {
                        amount, date := page.Amount(txn), page.Date(txn)
                        if amount <= 0 || date <= 0 {
                                continue
                        }
                        day := date/86400 - int(startDay)
                        if day >= 0 && day < len(series.daily) {
                                series.daily[day] += amount
                        }
                        series.hourly[time.Unix(int64(date), 0).UTC().Hour()] += amount
                }
                scanned += len(page.Transactions)
                if page.NextOffset == "" || scanned >= revenueStatsMaxRowsScan {
                        break
                }
                if oldest := page.Date(page.Transactions[len(page.Transactions)-1]); oldest > 0 && oldest/86400 < int(startDay) {
                        break
                }
                query.Offset = page.NextOffset
        }
        return series, nil
}

// tonRevenueDailySeries агрегирует кредиты TON-леджера пользователя или бота
// (нанотоны, единицы хранилища): дневная и почасовая серии за один проход.
func (r *Router) tonRevenueDailySeries(ctx context.Context, ownerUserID int64, startDay int64) (revenueSeries, error) {
        if r.deps.Gifts == nil {
                return emptyRevenueSeries(), nil
        }
        return collectRevenueSeries(ctx, func(query domain.StarsTransactionQuery) (revenueLedgerPage[domain.TonTransaction], error) {
                page, err := r.deps.Gifts.TonTransactions(ctx, ownerUserID, query)
                if err != nil {
                        return revenueLedgerPage[domain.TonTransaction]{}, err
                }
                return revenueLedgerPage[domain.TonTransaction]{
                        Transactions: page.Transactions,
                        NextOffset:   page.NextOffset,
                        Amount:       func(t domain.TonTransaction) int64 { return t.Amount },
                        Date:         func(t domain.TonTransaction) int { return t.Date },
                }, nil
        }, startDay)
}

// starsRevenueDailySeries — звёздный аналог (значения в звёздах).
func (r *Router) starsRevenueDailySeries(ctx context.Context, ownerUserID int64, startDay int64) (revenueSeries, error) {
        if r.deps.Stars == nil {
                return emptyRevenueSeries(), nil
        }
        return collectRevenueSeries(ctx, func(query domain.StarsTransactionQuery) (revenueLedgerPage[domain.StarsTransaction], error) {
                page, err := r.deps.Stars.ListTransactions(ctx, ownerUserID, query)
                if err != nil {
                        return revenueLedgerPage[domain.StarsTransaction]{}, err
                }
                return revenueLedgerPage[domain.StarsTransaction]{
                        Transactions: page.Transactions,
                        NextOffset:   page.NextOffset,
                        Amount:       func(t domain.StarsTransaction) int64 { return t.Amount },
                        Date:         func(t domain.StarsTransaction) int { return t.Date },
                }, nil
        }, startDay)
}

// channelTonRevenueDailySeries / channelStarsRevenueDailySeries — те же серии
// для канального леджера (владелец канала/мегагруппы).
func (r *Router) channelTonRevenueDailySeries(ctx context.Context, channelID int64, startDay int64) (revenueSeries, error) {
        ledger, ok := r.deps.Gifts.(channelGiftLedgerReader)
        if !ok {
                return emptyRevenueSeries(), nil
        }
        return collectRevenueSeries(ctx, func(query domain.StarsTransactionQuery) (revenueLedgerPage[domain.TonTransaction], error) {
                page, err := ledger.ChannelTonTransactions(ctx, channelID, query)
                if err != nil {
                        return revenueLedgerPage[domain.TonTransaction]{}, err
                }
                return revenueLedgerPage[domain.TonTransaction]{
                        Transactions: page.Transactions,
                        NextOffset:   page.NextOffset,
                        Amount:       func(t domain.TonTransaction) int64 { return t.Amount },
                        Date:         func(t domain.TonTransaction) int { return t.Date },
                }, nil
        }, startDay)
}

func (r *Router) channelStarsRevenueDailySeries(ctx context.Context, channelID int64, startDay int64) (revenueSeries, error) {
        ledger, ok := r.deps.Gifts.(channelGiftLedgerReader)
        if !ok {
                return emptyRevenueSeries(), nil
        }
        return collectRevenueSeries(ctx, func(query domain.StarsTransactionQuery) (revenueLedgerPage[domain.StarsTransaction], error) {
                page, err := ledger.ChannelStarsTransactions(ctx, channelID, query)
                if err != nil {
                        return revenueLedgerPage[domain.StarsTransaction]{}, err
                }
                return revenueLedgerPage[domain.StarsTransaction]{
                        Transactions: page.Transactions,
                        NextOffset:   page.NextOffset,
                        Amount:       func(t domain.StarsTransaction) int64 { return t.Amount },
                        Date:         func(t domain.StarsTransaction) int { return t.Date },
                }, nil
        }, startDay)
}

// emptyRevenueSeries — нулевые серии (нет леджера/депса): дневной график
// остаётся обязательным нулевым, почасовой — нулевой 24-точечный.
func emptyRevenueSeries() revenueSeries {
        return revenueSeries{daily: make([]int64, revenueStatsWindowDays), hourly: make([]int64, 24)}
}
