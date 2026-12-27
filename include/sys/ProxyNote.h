// FenOsa · 2026-12-27 · GPL-3.0
#pragma once

#include <QFile>
#include <QHostAddress>
#include <QJsonDocument>
#include <QJsonObject>
#include <QNetworkProxy>
#include <QRegularExpression>
#include <QSaveFile>
#include <QSet>
#include <QString>
#include <QTcpSocket>

// What the system's proxy was before it was ours, in the data folder: for the next start, in case this process does not get to take it back.
namespace Sys::ProxyNote {
    inline QString fileName() { return QStringLiteral("system-proxy.json"); }

    inline void write(const QJsonObject &note) {
        QSaveFile file{fileName()};
        if (!file.open(QIODevice::WriteOnly)) return;
        file.write(QJsonDocument(note).toJson(QJsonDocument::Compact));
        file.commit();
    }

    inline void remove() { QFile::remove(fileName()); }

    // Empty when there is none.
    inline QJsonObject take() {
        QFile file{fileName()};
        if (!file.open(QIODevice::ReadOnly)) return {};
        const auto note = QJsonDocument::fromJson(file.readAll()).object();
        file.remove(); // closes it first
        return note;
    }

    // Whether this proxy ("host:port", also several of them) is only on this computer and nobody serves it any more. Another VPN app may have been
    // closed meanwhile, or have left it behind: whoever got that back would have no internet.
    inline bool leadsNowhere(const QString &proxy) {
        static const QRegularExpression address(QStringLiteral(R"((\[[0-9a-fA-F:]+\]|[^\s/=;:@\[\]]+):(\d+))"));
        QSet<QString> asked;
        for (auto it = address.globalMatch(proxy); it.hasNext();) {
            const auto found = it.next();
            if (asked.contains(found.captured())) continue;
            asked.insert(found.captured());
            const auto host = found.captured(1).remove(u'[').remove(u']');
            const QHostAddress place = host.compare(QLatin1String("localhost"), Qt::CaseInsensitive) == 0 ? QHostAddress(QHostAddress::LocalHost) : QHostAddress(host);
            if (!place.isLoopback()) return false;
            QTcpSocket socket;
            socket.setProxy(QNetworkProxy::NoProxy);
            socket.connectToHost(place, found.captured(2).toUShort());
            if (socket.waitForConnected(300)) return false;
        }
        return !asked.isEmpty();
    }
}
