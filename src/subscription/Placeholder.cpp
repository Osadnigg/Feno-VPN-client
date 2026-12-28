// FenOsa · 2026-12-27 · GPL-3.0
#include "include/subscription/Placeholder.h"

#include "include/subscription/DocumentText.h"
#include "include/subscription/reading/Formats.h"

#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>
#include <QSet>
#include <QUrl>

#include <utility>

namespace Subscription {
    using namespace Qt::StringLiterals;

    namespace {
        // Goes through the servers of a document until one is real.
        class Search {
        public:
            bool onlyPlaceholders = true;
            std::optional<QString> name; // of the first one

            void json(const QByteArray &text) {
                const auto document = QJsonDocument::fromJson(text);
                if (document.isNull()) onlyPlaceholders = false;
                for (const auto &item : document.isArray() ? document.array() : QJsonArray{document.object()}) config(item.toObject());
            }

            void link(std::string_view line) {
                const auto text = QString::fromUtf8(line.data(), static_cast<qsizetype>(line.size()));
                const auto rest = text.section(u"://"_s, 1);
                if (rest.isEmpty()) {
                    onlyPlaceholders = false;
                    return;
                }
                if (text.startsWith("vmess://"_L1, Qt::CaseInsensitive)) {
                    const auto vmess = QJsonDocument::fromJson(QByteArray::fromBase64(rest.section(u'#', 0, 0).toLatin1())).object();
                    if (!vmess.isEmpty()) return server(vmess["add"_L1].toString(), portOf(vmess["port"_L1]), vmess["ps"_L1].toString());
                }
                const QUrl url(text);
                server(url.host(), url.port(), url.fragment(QUrl::FullyDecoded));
            }

        private:
            static int portOf(const QJsonValue &value) { return value.toVariant().toInt(); }

            void server(const QString &address, int port, const QString &title) {
                if (address != "0.0.0.0"_L1 && (address != "127.0.0.1"_L1 || port != 1)) onlyPlaceholders = false;
                else if (!name) name = title.trimmed().isEmpty() ? address : title.trimmed();
            }

            // A complete config of either core, or a single server of it.
            void config(const QJsonObject &config) {
                if (!config.contains("outbounds"_L1)) return outbound(config, {});
                for (const auto &item : config["outbounds"_L1].toArray()) outbound(item.toObject(), config["remarks"_L1].toString());
                for (const auto &item : config["endpoints"_L1].toArray()) outbound(item.toObject(), {});
            }

            // Without an address in the usual place it counts as real.
            void outbound(const QJsonObject &outbound, const QString &title) {
                static const QSet<QString> withoutServer{"freedom", "blackhole", "dns", "loopback", "direct", "block", "selector", "urltest"};
                if (withoutServer.contains(outbound["protocol"_L1].toString(outbound["type"_L1].toString()).toLower())) return;
                const auto own = title.isEmpty() ? outbound["tag"_L1].toString() : title;
                if (outbound.contains("server"_L1)) return server(outbound["server"_L1].toString(), portOf(outbound["server_port"_L1]), own);
                const auto settings = outbound["settings"_L1].toObject();
                auto peers = settings["vnext"_L1].toArray();
                if (peers.isEmpty()) peers = settings["servers"_L1].toArray();
                if (peers.isEmpty()) peers.append(settings);
                for (const auto &peer : std::as_const(peers)) server(peer["address"_L1].toString(), portOf(peer["port"_L1]), own);
            }
        };
    }

    std::optional<QString> PlaceholderIn(const QByteArray &document) {
        auto body = document;
        Text::trim(body);
        body = Reading::WithoutBase64(std::move(body));
        Search search;
        for (Text::Entries entries(Text::trimmed(Text::bytes(body))); search.onlyPlaceholders;) {
            const auto next = entries.next();
            if (!next) break;
            const auto entry = Text::trimmed(*next);
            if (entry.empty() || entry.starts_with('#') || entry.starts_with("//")) continue;
            if (entry.starts_with('{') || entry.starts_with('[')) search.json(Text::copied(entry));
            else search.link(entry);
        }
        return search.onlyPlaceholders ? search.name : std::nullopt;
    }
}
