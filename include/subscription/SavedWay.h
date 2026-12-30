// FenOsa · 2026-12-30 · GPL-3.0
#pragma once

#include "include/api/RPC.h"

#include <QString>

namespace Subscription {
    // The way of a request through the servers that are saved already, for while no connection runs. The core puts up a box for this
    // request alone: without Tun, without an entrance for other programs, and without a word to the rest of FenOsa about a connection.
    struct SavedAnswer {
        libcore::SubscriptionResp response; // status 0: no answer
        QString server; // the one that helped
        int asked = 0;  // how many servers there were to try; 0: none
    };

    // Blocks, for up to a minute if all of them are silent.
    SavedAnswer AskThroughSaved(const libcore::SubscriptionReq &request);

    // Whether a host could lately be reached only through a saved server. It is then asked that way at once.
    bool NeedsSavedWay(const QString &host);
    void SetNeedsSavedWay(const QString &host, bool needs);
}
