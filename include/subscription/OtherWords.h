// FenOsa · 2026-12-27 · GPL-3.0
#pragma once

#include "include/subscription/GroupCleanup.h"

#include <QByteArray>
#include <QHash>
#include <QSet>
#include <QString>

#include <optional>

// A provider may describe a server to other apps in other words: with all addresses that it chooses from instead of one that need not answer, or
// with settings that a link has no place for. Those apps get whole configurations of Xray, and a configuration is told by its name.
namespace Subscription {
    // What is known about a server of the group from before.
    struct KnownWords {
        bool isOther = false;  // it has the words for another app
        bool isSilent = false; // and does not answer with those that it has
        bool isTried = false;  // the others were tried, and it did not answer with them
    };

    // A server keeps its words until it does not answer; then it gets the others. For one that is new, or has not been tried in the other words yet,
    // the link will do, unless the server chooses from many: a link has only one of them.
    constexpr bool TakesOtherWords(bool choosesItself, const std::optional<KnownWords> &known) {
        if (!known) return choosesItself;
        if (!known->isOther && !known->isSilent) return choosesItself && !known->isTried;
        return known->isOther != known->isSilent;
    }

    class OtherWords {
    public:
        // Whether a document is what those apps get. Then there is nobody else to ask.
        static bool areIn(const QByteArray &document);

        // What another app gets. withRules: the rules of the provider about sites come along.
        void learn(const QByteArray &configs, bool withRules);
        // A server that the group has now. isKept: if it has the words for another app, they stay, as the provider has not told them this time.
        void remember(const ServerPtr &server, bool isSilent, bool isKept, bool isTried);
        // More than one server of the document has this name, so nobody can tell which is meant.
        void forget(const QString &name);

        // For a server from a link: itself, or the same server in the other words.
        [[nodiscard]] ServerPtr choose(const ServerPtr &link);
        // The user's filters refuse what was chosen for this server, so it stays the link.
        void refuse(const ServerPtr &link);

        // By the key of the name: the words that a server has not got, and the servers that have changed theirs.
        [[nodiscard]] const QHash<QString, ServerPtr> &spares() const { return spare; }
        [[nodiscard]] const QSet<QString> &changed() const { return swapped; }

        static QString keyOf(const QString &name);

    private:
        struct Entry {
            ServerPtr server;
            bool choosesItself = false;
        };

        QHash<QString, Entry> entries;
        QHash<QString, KnownWords> known;
        QHash<QString, ServerPtr> kept; // the words for another app that saved servers have
        QHash<QString, ServerPtr> spare;
        QSet<QString> swapped;
    };
}
