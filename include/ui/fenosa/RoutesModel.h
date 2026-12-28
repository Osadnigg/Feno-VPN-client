// FenOsa · 2026-12-21 · GPL-3.0
#pragma once

#include "include/database/entities/RouteProfile.h"
#include "include/routing/PersonalRules.h"
#include "include/routing/Sites.h"

#include <algorithm>

namespace FenosaRouting {
    inline QString ruleName(const Entry &entry, bool direct) { return ruleName(entry.attr, entry.enabled, direct); }

    inline QList<Entry> entries(const Configs::RouteProfile &profile, bool apps, bool direct = false) {
        QList<Entry> result;
        for (const auto &rule : profile.Rules) {
            const auto field = ownedField(*rule);
            if ((rule->outboundID == Configs::directID) != direct || field.isEmpty() || field.startsWith("process_") != apps) continue;
            for (const auto &value : rule->get_current_value_string(field))
                result.append({field, value, !rule->disabled});
        }
        return result;
    }

    // The caller works on a deep copy. Reject a name collision instead of
    // extending a rule whose conditions have been changed in the full editor.
    inline bool append(Configs::RouteProfile &profile, const QList<Entry> &items, bool direct) {
        QMap<QString, QStringList> groups;
        for (const auto &item : items) groups[ruleName(item, direct)] << item.value;
        for (auto it = groups.cbegin(); it != groups.cend(); ++it) {
            const auto attr = it.key().section(" / ", 1, 1);
            std::shared_ptr<Configs::RouteRule> target;
            for (const auto &rule : std::as_const(profile.Rules)) {
                if (rule->name != it.key()) continue;
                if (ownedField(*rule) != attr || target) return false;
                target = rule;
            }
            if (!target) {
                target = std::make_shared<Configs::RouteRule>();
                target->name = it.key();
                target->outboundID = direct ? Configs::directID : Configs::proxyID;
                target->disabled = it.key().endsWith(" / off");
                // Personal exceptions precede personal VPN rules, independent of creation order.
                auto pos = profile.Rules.end();
                if (direct) {
                    pos = std::find_if(profile.Rules.begin(), profile.Rules.end(), [](const auto &rule) {
                        return rule->outboundID == Configs::proxyID && !ownedField(*rule).isEmpty();
                    });
                }
                profile.Rules.insert(pos, target);
            }
            auto values = target->get_current_value_string(attr);
            values.append(it.value());
            values.removeDuplicates();
            target->set_field_value(attr, values);
        }
        return true;
    }

    inline bool remove(Configs::RouteProfile &profile, const Entry &item, bool direct) {
        for (qsizetype i = 0; i < profile.Rules.size(); ++i) {
            auto &rule = profile.Rules[i];
            if (rule->name != ruleName(item, direct) || ownedField(*rule) != item.attr) continue;
            auto values = rule->get_current_value_string(item.attr);
            if (!values.removeAll(item.value)) return false;
            if (values.isEmpty()) profile.Rules.removeAt(i);
            else rule->set_field_value(item.attr, values);
            return true;
        }
        return false;
    }
}
