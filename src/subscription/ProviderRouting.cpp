// FenOsa · 2026-12-23 · GPL-3.0
#include "include/subscription/ProviderRouting.h"

#include "include/base/UserLog.h"
#include "include/routing/EmbeddedRouting.h"
#include "include/subscription/DocumentReader.h"
#include "include/subscription/OtherWords.h"

#include <QHostAddress>
#include <QUrl>

namespace Subscription {
    QString RoutingOf(const Download &download) {
        const bool off = download.routing.compare(QLatin1String("off"), Qt::CaseInsensitive) == 0;
        if (!download.routing.isEmpty() && !off) return download.routing;
        if (const auto link = RoutingLinkIn(download.body); !link.isEmpty()) return link;
        return off ? download.routing : Routing::EmbeddedRouting(download.body);
    }

    namespace {
        constexpr QLatin1String happ("Happ/2.0"), incy("INCY/2.1.0");

        // Without a document if the provider has turned this app away.
        Download askAs(QLatin1String app, const QString &url, RequestIdentity identity) {
            identity.userAgent = app;
            auto download = Fetch(url, app, identity);
            if (const auto &device = download.device; device.refused()) {
                LogForUser(QStringLiteral("[Routes] provider refused: required %1, limit %2, blocked %3").arg(device.required()).arg(device.limitReached).arg(device.blocked));
                download.body.clear();
                if (download.ok()) download.error = QStringLiteral("refused");
            }
            return download;
        }
    }

    QString AskForRouting(const QString &url, RequestIdentity identity) {
        if (QUrl(url).scheme() != QLatin1String("https")) return {};
        const auto download = askAs(happ, url, std::move(identity));
        return download.ok() ? RoutingOf(download) : QString();
    }

    OtherAnswer AskAsOtherApps(const QString &url, const RequestIdentity &identity) {
        OtherAnswer answer;
        const QUrl address(url);
        if (address.scheme() != QLatin1String("https") && !QHostAddress(address.host()).isLoopback()) return answer;
        for (const auto app : {happ, incy}) {
            if (identity.userAgent.startsWith(app.first(app.indexOf(u'/') + 1), Qt::CaseInsensitive)) continue;
            const auto download = askAs(app, url, identity);
            if (download.ok() && !download.placeholder) {
                if (answer.routing.isEmpty()) answer.routing = RoutingOf(download);
                if (OtherWords::areIn(download.body)) {
                    answer.configs = download.body;
                    answer.hasFailed = false;
                    return answer;
                }
                continue;
            }
            answer.hasFailed = true;
            if (download.device.refused()) return answer; // the device, so another name will not help
        }
        return answer;
    }
}
