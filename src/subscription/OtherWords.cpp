// FenOsa · 2026-12-27 · GPL-3.0
#include "include/subscription/OtherWords.h"

#include "include/database/entities/Profile.h"
#include "include/subscription/DocumentReader.h"
#include "include/subscription/reading/Formats.h"

#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>

#include <algorithm>

namespace Subscription {
    using namespace Qt::StringLiterals;

    namespace {
        QJsonArray configsIn(const QByteArray &document) {
            const auto json = QJsonDocument::fromJson(document);
            switch (Reading::FormatOf(json)) {
            case Reading::JsonFormat::XrayConfigs: return json.array();
            case Reading::JsonFormat::XrayConfig: return {json.object()};
            default: return {};
            }
        }

        // Whether a rule is for some connections only. One without conditions says where all of them go.
        bool isForSome(const QJsonObject &rule) {
            static const QStringList conditions{u"domain"_s, u"domains"_s, u"ip"_s, u"port"_s, u"sourcePort"_s, u"source"_s, u"sourceIP"_s, u"user"_s, u"protocol"_s, u"attrs"_s, u"process"_s};
            return std::ranges::any_of(conditions, [&rule](const QString &condition) { return rule.contains(condition); });
        }

        // The rules of a provider that name sites or addresses. What leads from one choice of servers to the next has to stay.
        QJsonObject withoutProviderRules(QJsonObject routing) {
            QJsonArray left;
            for (const auto &item : routing["rules"_L1].toArray()) {
                const auto rule = item.toObject();
                if (rule.contains("balancerTag"_L1) || rule.contains("inboundTag"_L1) || !isForSome(rule)) left.append(rule);
            }
            routing["rules"_L1] = left;
            return routing;
        }

        // Whether the server measures several and takes the best.
        bool choosesItself(const QJsonObject &config) {
            const auto balancers = config["routing"_L1].toObject()["balancers"_L1].toArray();
            return std::any_of(balancers.begin(), balancers.end(), [](const QJsonValue &balancer) {
                const auto strategy = balancer.toObject()["strategy"_L1].toObject()["type"_L1].toString();
                return !strategy.compare("leastPing"_L1, Qt::CaseInsensitive) || !strategy.compare("leastLoad"_L1, Qt::CaseInsensitive);
            });
        }

        bool hasOtherWords(const Configs::Profile &server) {
            const auto *custom = server.Custom();
            return custom != nullptr && custom->type == QLatin1String(Configs::Custom::CustomXrayFullConfig);
        }
    }

    QString OtherWords::keyOf(const QString &name) { return name.simplified().toLower(); }

    bool OtherWords::areIn(const QByteArray &document) { return !configsIn(document).isEmpty(); }

    void OtherWords::learn(const QByteArray &configs, bool withRules) {
        QSet<QString> seen, repeated;
        for (const auto &item : configsIn(configs)) {
            const auto config = item.toObject();
            const auto key = keyOf(config["remarks"_L1].toString());
            if (key.isEmpty()) continue;
            if (seen.contains(key)) repeated.insert(key);
            seen.insert(key);
            // Never bring across unrelated listeners, file logging or API configuration.
            QJsonObject safe;
            for (const auto part : {"remarks"_L1, "inbounds"_L1, "outbounds"_L1, "routing"_L1, "dns"_L1, "observatory"_L1, "burstObservatory"_L1}) {
                if (config.contains(part)) safe.insert(part, config[part]);
            }
            if (!withRules && safe.contains("routing"_L1)) safe["routing"_L1] = withoutProviderRules(safe["routing"_L1].toObject());
            ReadDocument(QJsonDocument(QJsonArray{safe}).toJson(QJsonDocument::Compact), {.server = [&](ServerPtr server) {
                             if (hasOtherWords(*server)) entries.insert(key, {std::move(server), choosesItself(config)});
                         }});
        }
        for (const auto &key : repeated) entries.remove(key);
    }

    void OtherWords::remember(const ServerPtr &server, bool isSilent, bool isKept, bool isTried) {
        const auto key = keyOf(server->outbound->name);
        if (key.isEmpty()) return;
        const bool isOther = hasOtherWords(*server);
        if (known.contains(key)) { // two of one name
            known[key] = {};
            kept.insert(key, nullptr);
            return;
        }
        known.insert(key, {.isOther = isOther, .isSilent = isSilent, .isTried = isTried});
        if (!isOther || !isKept) return;
        // Like one that has just arrived: the saved one may be deleted before.
        const auto same = std::make_shared<Configs::Profile>();
        same->type = server->type;
        same->name = server->name;
        same->outbound = server->outbound;
        kept.insert(key, same);
    }

    void OtherWords::forget(const QString &name) {
        const auto key = keyOf(name);
        entries.remove(key);
        kept.remove(key);
        known.remove(key);
    }

    ServerPtr OtherWords::choose(const ServerPtr &link) {
        const auto key = keyOf(link->outbound->name);
        const auto saved = known.contains(key) ? std::optional(known.value(key)) : std::nullopt;
        const auto entry = entries.value(key);
        const auto other = entry.server != nullptr ? entry.server : kept.value(key);
        if (key.isEmpty() || other == nullptr) return link;
        const bool takesOther = entry.server != nullptr ? TakesOtherWords(entry.choosesItself, saved) : true;
        other->outbound->name = link->outbound->name;
        spare.insert(key, takesOther ? link : other);
        if (saved && saved->isOther != takesOther) swapped.insert(key);
        return takesOther ? other : link;
    }

    void OtherWords::refuse(const ServerPtr &link) {
        const auto key = keyOf(link->outbound->name);
        spare.remove(key);
        swapped.remove(key);
    }
}
