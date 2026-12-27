// FenOsa · 2026-12-27 · GPL-3.0
#pragma once

#include <QByteArray>
#include <QString>

#include <optional>

namespace Subscription {
    // The name of the first "server" if the document has nothing but such ones by which providers say something to the user, for instance that
    // the app is not supported. Nobody can connect to them. The phone's engine has the same rule in core/mobile/document.go.
    std::optional<QString> PlaceholderIn(const QByteArray &document);
}
