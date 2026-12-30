// FenOsa · 2026-12-30 · GPL-3.0
#include "include/subscription/ServerOrder.h"

#include <QHash>

#include <algorithm>
#include <tuple>

namespace Subscription {
    QList<int> ServersToTry(const QList<KnownServer> &all, int last, qsizetype limit) {
        // The same meaning as Configs::kLatencyConnectOnly and kLatencyInconclusive.
        const auto rank = [](int latency) { return latency > 0 || latency == -2 ? 0 : latency == 0 || latency == -3 ? 1 : 2; };
        auto servers = all;
        std::ranges::stable_sort(servers, {}, [&](const KnownServer &server) { return std::tuple(server.id != last, rank(server.latency), server.latency); });

        struct Placed {
            int turn, id;
            bool isLast;
            int rank;
        };
        QHash<int, int> turns;
        QList<Placed> placed;
        for (const auto &server : servers) placed.append({turns[server.gid]++, server.id, server.id == last, rank(server.latency)});
        std::ranges::stable_sort(placed, {}, [](const Placed &one) { return std::tuple(!one.isLast, one.rank, one.turn); });

        QList<int> chosen;
        for (const auto &one : placed.first(std::min(limit, placed.size()))) chosen << one.id;
        return chosen;
    }
}
