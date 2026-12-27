// FenOsa · 2026-12-23 · GPL-3.0
#pragma once

#include "include/subscription/Download.h"
#include "include/subscription/GroupCleanup.h"
#include "include/subscription/GroupDiff.h"
#include "include/subscription/OtherWords.h"
#include "include/subscription/Outcome.h"
#include "include/subscription/ServerTwins.h"

#include <functional>
#include <memory>
#include <optional>

namespace Subscription {
    class ServerIntake;

    // Who gets to see what an update did, besides the log.
    enum class Surface {
        Log,    // nobody: it runs by itself
        Report, // the user, who has just added the subscription: only what went wrong
    };

    // Starts a test of these servers and returns at once.
    using StartTest = std::function<void(const QList<int> &servers)>;

    // One update of a group from its address. Blocks until the servers are in the group; the tests that the group wants
    // after it are only started.
    class GroupRefresh {
    public:
        // Either may be empty: then there is nobody to test.
        struct Tests {
            StartTest countries;
            StartTest latencies;
        };

        // silent: servers that do not answer, besides those that a test has found. tried: those that did not answer in the other words.
        GroupRefresh(int gid, Surface surface, Tests tests, QSet<int> silent = {}, QSet<int> tried = {});

        UpdateOutcome run();

        // After an update that went well, the words of the provider that its servers have not got, and the servers that have others now.
        // Without a value: the provider has not told them this time.
        [[nodiscard]] const std::optional<QHash<int, ServerPtr>> &spares() const { return spareWords; }
        [[nodiscard]] const QList<int> &changedWords() const { return onTrial; }
        // The server whose connection has begun anew with what the update has brought, or -1.
        [[nodiscard]] int reconnected() const { return restarted; }

    private:
        // The steps in their order. False: this was the last one, and `outcome` says why.
        bool load();
        bool worthTaking();
        bool makeRoom();
        bool takeServers();
        void settle();
        void announce();
        void startTests() const;
        void nameGroup() const;
        void takeRouting();
        void askOthers();
        void noteWords();

        void refusedByDevice();
        void notLoaded();
        bool nothingToTake(ImportReport report, const QString &error);
        void saveNotes() const;
        void show(const ImportReport &report) const;

        [[nodiscard]] bool passes(Configs::Profile &server, const QByteArray &content) const;
        void readSaved();
        void applyUpdates(const QList<ServerUpdate> &updates, const ServerIntake &intake);
        void applyChanges(const GroupChanges &changes, const ServerIntake &intake);
        void exchange(const QList<int> &leaving, QList<int> order) const;
        void reconnectUpdated();

        std::shared_ptr<Configs::Group> group;
        Surface surface;
        Tests tests;
        UpdateOutcome outcome;

        QString url;
        RequestIdentity identity;
        Download download;
        QSet<int> silent;
        QSet<int> tried;
        ServerTwins twins;
        OtherWords words;
        bool hasAskedOthers = false;
        bool othersFailed = false;
        std::optional<QHash<int, ServerPtr>> spareWords;
        QList<int> onTrial;
        bool wantsRouting = false;
        bool nameless = false; // the user has not given the group a name

        Configs::SubscriptionOptions options;
        std::optional<ImportFilter> filter;
        QHash<QByteArray, QString> verdicts; // where servers with such settings were found to exit
        std::optional<GroupCleanup> cleanup;

        QList<int> before;        // the group as it was, with what is not from the subscription
        QList<SavedServer> saved; // its servers that are compared with the new ones
        QSet<int> working;        // those of them that stay even if the subscription has them no more
        bool cleared = false;     // there was nothing left to compare

        QList<int> replaced;  // servers with new settings in the old row
        QSet<int> kept;
        QList<int> untested;
        int updatedRunning = -1;
        int restarted = -1;
        QString changes; // for the log
    };
}
