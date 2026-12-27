// FenOsa · 2026-12-27 · GPL-3.0
#pragma once

#include <QFile>
#include <QJsonDocument>
#include <QJsonObject>
#include <QSaveFile>
#include <QString>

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
}
