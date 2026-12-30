// FenOsa · 2026-12-30 · GPL-3.0
#pragma once

#include <QList>

namespace Subscription {
    // What is known about a saved server, as far as it matters for borrowing it.
    struct KnownServer {
        int id = -1;
        int gid = -1;
        int latency = 0; // as in Configs::Profile
    };

    // The servers to try, the likeliest first: `last`, which worked for the user, and then those that answered at the last test, those
    // never tested and the silent ones. The groups take turns, because the servers of one provider often fail together.
    QList<int> ServersToTry(const QList<KnownServer> &all, int last, qsizetype limit);
}
