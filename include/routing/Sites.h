// FenOsa · 2026-12-29 · GPL-3.0
#pragma once

#include "include/validation/Validation.h"

#include <QHostAddress>
#include <QRegularExpression>
#include <QSet>
#include <QStringList>
#include <QUrl>

// Sites that the user typed or pasted. core/mobile/rules.go does the same on Android.
namespace FenosaRouting {
    struct Entry {
        QString attr;
        QString value;
        bool enabled = true;

        QString key() const { return attr + ':' + value; }
    };

    struct Pasted {
        QList<Entry> sites;
        QStringList bad; // words that are no address
    };

    inline const QRegularExpression &webScheme() {
        static const QRegularExpression scheme(QStringLiteral("^(?:(?:https?|wss?):/*|//)(?=.)"), QRegularExpression::CaseInsensitiveOption);
        return scheme;
    }

    // Whoever pastes a link means the whole site. What is left must not be a zone such as co.uk.
    inline QString withoutWWW(const QString &host) {
        static const QSet<QString> zones = {"ac", "co", "com", "edu", "gob", "gov", "net", "org"};
        const auto rest = host.mid(4);
        if (!host.startsWith("www.") || !rest.contains('.') || (rest.section('.', 1).size() == 2 && zones.contains(rest.section('.', 0, 0)))) return host;
        return rest;
    }

    // One address. An IP with a bad prefix must never turn into a single-host rule via URL parsing.
    inline Entry site(const QString &input, bool exact) {
        auto text = input.trimmed();
        static const QRegularExpression space("\\s"), pathStart(R"([/?#\\])");
        if (text.isEmpty() || text.contains(space)) return {};
        const auto bare = text.startsWith('[') && text.endsWith(']') ? text.mid(1, text.size() - 2) : text;
        if (Validation::Ip(bare).isEmpty()) return {"ip_cidr", QHostAddress(bare).toString()};
        if (!text.contains("://") && text.contains('/') && Validation::Ip(text.section('/', 0, 0)).isEmpty()) {
            if (!Validation::Cidr(text).isEmpty()) return {};
            const auto [address, bits] = QHostAddress::parseSubnet(text);
            if (bits < 0 || bits == 0) return {}; // All traffic has its own mode.
            return {"ip_cidr", address.toString() + '/' + QString::number(bits)};
        }

        if (const auto scheme = webScheme().match(text); scheme.hasMatch()) text = text.mid(scheme.capturedLength());
        else if (text.contains("://")) return {};
        if (const auto end = text.indexOf(pathStart); end >= 0) text.truncate(end); // the rest of a link may be anything
        const QUrl url("https://" + text, QUrl::StrictMode);
        if (!url.isValid() || !url.userInfo().isEmpty() || url.host().isEmpty()) return {};
        QString host = url.host();
        if (host.endsWith('.')) host.chop(1);
        if (Validation::Ip(host).isEmpty()) {
            if (!text.startsWith('[') && !text.startsWith(host)) return {}; // QUrl reads 37.6 as 37.0.0.6
            return {"ip_cidr", QHostAddress(host).toString()};
        }
        const auto ace = QString::fromLatin1(QUrl::toAce(host)).toLower();
        static const QRegularExpression label("^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$");
        static const QRegularExpression onlyNumbers("^[0-9.]+$");
        if (!ace.contains('.') || ace.size() > 253 || onlyNumbers.match(ace).hasMatch()) return {};
        for (const auto &part : ace.split('.')) {
            if (!label.match(part).hasMatch()) return {};
        }
        if (exact) return {"domain", ace};
        return {"domain_suffix", withoutWWW(ace)};
    }

    // Takes off what stands around an address in a text.
    inline QString tidy(QString piece) {
        static const QRegularExpression before(QStringLiteral("^[\"'`«»“”„‘’<>(){}•·*–—.-]+")), after(QStringLiteral("[\"'`«»“”„‘’<>(){}.!?]+$"));
        piece.remove(before).remove(after);
        if (piece.count(':') == 1 && piece.endsWith(':')) piece.chop(1); // more of them are an IPv6 address
        if (piece.startsWith('[') && piece.endsWith(']') && !piece.contains(':')) piece = piece.mid(1, piece.size() - 2);
        return piece;
    }

    // Addresses in any form: links, several on a line, with quotes, commas and the marks of a list around them.
    inline Pasted sites(QString text, bool exact) {
        static const QRegularExpression invisible(QStringLiteral("[\\x{200B}-\\x{200D}\\x{2060}\\x{FEFF}\\x{00AD}]")), space("\\s+", QRegularExpression::UseUnicodePropertiesOption),
            comma("[,;]"), namedLink(R"(\[[^\[\]]*\]\(([^()\s]+)\))"), numbering("^\\d{1,3}[.)]$"), letters("[\\p{L}\\p{Nd}]"),
            file("\\.(?:html?|php|aspx?|jsp|jpe?g|png|gif|webp|svg|js|css|json|xml|pdf|txt)$", QRegularExpression::CaseInsensitiveOption);
        Pasted found;
        QSet<QString> known;
        for (const auto &word : text.remove(invisible).replace(namedLink, " \\1 ").split(space, Qt::SkipEmptyParts)) {
            if (numbering.match(word).hasMatch()) continue;
            bool inPath = false; // a comma can also stand inside of a link
            for (auto piece : word.split(comma, Qt::SkipEmptyParts)) {
                piece = tidy(piece);
                if (!letters.match(piece).hasMatch()) continue;
                const auto entry = site(piece, exact);
                const bool isLink = webScheme().match(piece).hasMatch();
                if (inPath && !isLink && (entry.value.isEmpty() || file.match(piece).hasMatch())) continue;
                if (entry.value.isEmpty()) {
                    found.bad << piece;
                    continue;
                }
                if (!known.contains(entry.key())) found.sites << entry;
                known.insert(entry.key());
                if (isLink) piece.remove(webScheme());
                inPath = (inPath && !isLink) || (entry.attr != "ip_cidr" && !piece.section('/', 1).isEmpty());
            }
        }
        return found;
    }
}
