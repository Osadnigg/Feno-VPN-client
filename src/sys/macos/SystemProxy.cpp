// FenOsa · 2026-12-23 · GPL-3.0
#include "include/sys/SystemProxy.hpp"

#include <QHash>
#include <QJsonArray>
#include <QMutex>

#include "include/sys/ProxyNote.h"
#include "include/sys/RunTool.h"

#include <optional>

// macOS keeps a proxy for each network service (Wi-Fi, Ethernet …), and three kinds of it.

namespace {
    QMutex systemProxyMutex;
    bool systemProxyIsOurs = false;

    // Service -> kind -> [host, port] of the proxies that were on before ours.
    QJsonObject proxiesBefore;

    // [host, port] of ours; more than one if the port has changed meanwhile.
    QList<QStringList> allOurs;

    constexpr const char *kProxyKinds[] = {"webproxy", "securewebproxy", "socksfirewallproxy"};

    QString networkSetup(const QStringList &arguments, QByteArray *output = nullptr) {
        return Sys::RunTool(QStringLiteral("/usr/sbin/networksetup"), arguments, QStringLiteral("networksetup"), output);
    }

    // The first line only explains the list, and a star stands before a service that is switched off.
    QStringList servicesIn(const QByteArray &list) {
        auto lines = QString::fromUtf8(list).split(u'\n', Qt::SkipEmptyParts);
        if (!lines.isEmpty()) lines.removeFirst();
        lines.removeIf([](const QString &line) { return line.startsWith(u'*'); });
        return lines;
    }

    QString allServices(QStringList &services) {
        QByteArray list;
        const auto problem = networkSetup({QStringLiteral("-listallnetworkservices")}, &list);
        if (problem.isEmpty()) services = servicesIn(list);
        return problem;
    }

    // [host, port], or empty when it is off; nothing when the system does not tell. The tool writes "Enabled: Yes", "Server: …" and "Port: …"
    // in lines.
    std::optional<QStringList> proxyInUse(const QString &service, const QString &kind) {
        QByteArray output;
        if (!networkSetup({QStringLiteral("-get") + kind, service}, &output).isEmpty()) return {};
        QHash<QString, QString> values;
        for (const auto &line : QString::fromUtf8(output).split(u'\n')) values.insert(line.section(u':', 0, 0).trimmed(), line.section(u':', 1).trimmed());
        if (values.value(QStringLiteral("Enabled")) != QLatin1String("Yes") || values.value(QStringLiteral("Server")).isEmpty()) return QStringList();
        return QStringList{values.value(QStringLiteral("Server")), values.value(QStringLiteral("Port"))};
    }

    QStringList listOf(const QJsonValue &proxy) {
        const auto parts = proxy.toArray();
        return parts.size() == 2 ? QStringList{parts[0].toString(), parts[1].toString()} : QStringList();
    }

    // Setting an address switches the proxy on as well.
    QString useProxy(const QString &service, const QString &kind, const QStringList &proxy) {
        return networkSetup(QStringList{QStringLiteral("-set") + kind, service} + proxy);
    }

    // The proxy that was there before, or none.
    QString giveBack(const QString &service, const QString &kind, const QJsonObject &before) {
        const auto proxy = listOf(before[service].toObject()[kind]);
        if (!proxy.isEmpty() && !Sys::ProxyNote::leadsNowhere((proxy[0].contains(u':') ? u'[' + proxy[0] + u']' : proxy[0]) + u':' + proxy[1])) {
            return useProxy(service, kind, proxy);
        }
        return networkSetup({QStringLiteral("-set") + kind + QStringLiteral("state"), service, QStringLiteral("off")});
    }

    // One failure does not stop the rest.
    template <typename Step>
    QString forEveryProxy(const QStringList &services, const Step &step) {
        QStringList problems;
        for (const auto &service : services) {
            for (const auto *kind : kProxyKinds) {
                if (const QString problem = step(service, QString::fromLatin1(kind)); !problem.isEmpty()) problems << problem;
            }
        }
        return problems.join(QStringLiteral("; "));
    }
}

QString SystemProxy_Apply(const QString &host, int port, const QString &) {
    const QMutexLocker lock(&systemProxyMutex);
    QStringList services;
    if (const auto problem = allServices(services); !problem.isEmpty()) return problem;
    const QStringList ours{host, QString::number(port)};
    for (const auto &service : services) {
        if (proxiesBefore.contains(service)) continue; // it shows ours already
        QJsonObject own;
        for (const auto *kind : kProxyKinds) {
            const auto proxy = proxyInUse(service, QString::fromLatin1(kind)).value_or(QStringList());
            if (!proxy.isEmpty() && proxy != ours) own.insert(QString::fromLatin1(kind), QJsonArray::fromStringList(proxy));
        }
        proxiesBefore.insert(service, own);
    }
    // First the note, then the change: the other way round, a crash between them would leave the setting behind for good.
    Sys::ProxyNote::write({{QStringLiteral("ours"), QJsonArray::fromStringList(ours)}, {QStringLiteral("before"), proxiesBefore}});
    systemProxyIsOurs = true;
    if (!allOurs.contains(ours)) allOurs << ours;
    return forEveryProxy(services, [&ours](const QString &service, const QString &kind) { return useProxy(service, kind, ours); });
}

QString SystemProxy_Clear() {
    const QMutexLocker lock(&systemProxyMutex);
    if (!systemProxyIsOurs) return {};
    QStringList services;
    if (const auto problem = allServices(services); !problem.isEmpty()) return problem;
    // What the user has chosen meanwhile stays, and so does a service that has appeared since.
    services.removeIf([](const QString &service) { return !proxiesBefore.contains(service); });
    const auto problems = forEveryProxy(services, [](const QString &service, const QString &kind) {
        const auto now = proxyInUse(service, kind);
        return now && !allOurs.contains(*now) ? QString() : giveBack(service, kind, proxiesBefore);
    });
    if (!problems.isEmpty()) return problems;
    systemProxyIsOurs = false;
    allOurs.clear();
    proxiesBefore = {};
    Sys::ProxyNote::remove();
    return {};
}

void SystemProxy_RecoverAfterCrash() {
    const QMutexLocker lock(&systemProxyMutex);
    const auto note = Sys::ProxyNote::take();
    const auto ours = listOf(note[QStringLiteral("ours")]);
    QStringList services;
    if (ours.isEmpty() || !allServices(services).isEmpty()) return;
    forEveryProxy(services, [&](const QString &service, const QString &kind) {
        return proxyInUse(service, kind) == ours ? giveBack(service, kind, note[QStringLiteral("before")].toObject()) : QString();
    });
}
