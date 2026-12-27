// FenOsa · 2026-12-23 · GPL-3.0
#pragma once

#include "include/subscription/Download.h"

// The routing rules that a provider sends with its servers.
namespace Subscription {
    // What came with a document: a link from the header or the text, or the rules of the configurations in it.
    // "off" when the provider says that it has none; empty when it says nothing.
    QString RoutingOf(const Download &download);

    // Asks for the rules alone, as another app. Over HTTPS only.
    QString AskForRouting(const QString &url, RequestIdentity identity);

    // What a provider gives to the other apps that it knows.
    struct OtherAnswer {
        QByteArray configs; // whole configurations of Xray, if an app gets them
        QString routing;    // the rules that came along
        bool hasFailed = false; // no app has got any this time, but one of them has got no answer
    };

    // Asks as Happ, and if that brings no configurations, as INCY. Over HTTPS only, or on this computer.
    OtherAnswer AskAsOtherApps(const QString &url, const RequestIdentity &identity);
}
