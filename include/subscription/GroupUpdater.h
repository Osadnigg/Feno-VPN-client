// FenOsa · 2026-12-23 · GPL-3.0
#pragma once

#include "include/subscription/AutoUpdate.h"
#include "include/subscription/GroupRefresh.h"
#include "include/subscription/JobQueue.h"

#include <QHash>
#include <QMutex>
#include <QObject>
#include <QStringList>

namespace Subscription {
    struct ImportFile {
        QString text;
        // Without the folder and the extension; empty for a text that is not from a file.
        QString name;
    };

    // Everything that brings servers in: updates and imports. They run one after another in the background, in the order in which
    // they were asked for.
    class GroupUpdater : public QObject {
        Q_OBJECT

    public:
        // These are called in the background when the job is over, whether it went well or not.
        using Finish = std::function<void()>;
        using OutcomeFinish = std::function<void(const UpdateOutcome &)>;

        // Tests servers for an update, and has to return at once. interactive: the user has started the update.
        using Tester = std::function<void(const QList<int> &servers, bool interactive, const Finish &done)>;
        void SetUrlTester(Tester tester);
        // Finds out the countries where servers exit, for the rules about countries.
        void SetCountryTester(Tester tester);

        // Updates a subscription. If it is waiting for an update or being updated already, `finish` is called at once.
        void RefreshGroup(int gid, const Finish &finish = {}, Surface surface = Surface::Log);
        // The same, but `done` waits for the update that there is already.
        void RefreshWithOutcome(int gid, Surface surface, const OutcomeFinish &done);

        // Whether the subscription is waiting for an update or being updated.
        [[nodiscard]] bool IsBusy(int gid);
        // Whether there is no work at all.
        [[nodiscard]] bool IsIdle();

        // Starts the updates that are due. startup: the program has just started, and some subscriptions want more then.
        // This and the next one are for the interface thread.
        void CheckAutoUpdate(bool startup = false);
        // These servers have been tested. One that does not answer gets the other words of its provider and is tested again; if that does not
        // help, it gets its own back. Not more often than once an hour.
        void Tested(const QList<int> &servers);
        // The same for a server whose connection does not answer.
        void Silent(int server);
        // When the next one is due, in Unix seconds; -1 for never.
        [[nodiscard]] qint64 NextAutoUpdate() const;

        // Makes a new group for the subscription and loads it.
        void SubscribeUrl(const QString &url, const Finish &finish = {}, const QString &name = {});
        // Only the routing rules of a subscription, for a group that has just begun to want them.
        void LoadProviderRules(int gid);

        // Tells the user what went wrong. The servers go to the group for own servers.
        void ImportFiles(const QList<ImportFile> &files, const Finish &finish = {});
        // Imports without any window.
        void ImportTextTo(int gid, const QString &text, const OutcomeFinish &done);
        void ImportUrlTo(int gid, const QString &url, const OutcomeFinish &done);

    signals:
        void refreshStateChanged(int gid);
        // A job about this group is over, -1 for the group that the main window shows.
        void asyncUpdateCallback(int gid);

    private:
        // These two need the lock.
        [[nodiscard]] bool isQueued(int gid) const { return waiters.contains(gid); }
        void queueUpdate(int gid, Surface surface, const Finish &finish, bool ofAll = false, const QSet<int> &silent = {});

        void queueImport(int gid, const std::function<UpdateOutcome()> &work, const OutcomeFinish &done);
        GroupRefresh::Tests testsFor(int gid, bool interactive);
        void afterCountryTest(int gid, bool interactive);
        void afterUrlTest(int gid, qint64 testedSince, const QList<int> &servers);
        void testSaved(int gid);
        void tested(const QList<int> &servers, bool isConnectionSilent);
        // Starts a test. False: there is nobody to do it.
        bool test(const QList<int> &servers, const Finish &done);
        QList<int> endTrials(const QList<int> &servers, QList<int> &returned);
        bool tryOtherWords(int gid, const QList<int> &silent, const Finish &afterTest, bool isConnectionSilent = false);
        [[nodiscard]] qint64 nextRunOf(const Configs::Group &group, const AutoUpdatePlan &plan) const;

        JobQueue jobs;

        QMutex mutex;
        // The groups with an update in the queue, and who waits for its end.
        QHash<int, QList<OutcomeFinish>> waiters;
        int leftOfAll = 0; // updates that RefreshAll has started
        Tester urlTester;
        Tester countryTester;

        // Only for jobs of the queue, so they need no lock. The words that servers of a group have not got, as its last update has brought them.
        QHash<int, QHash<int, ServerPtr>> spares;
        QHash<int, qint64> triedWords; // when a server has got others because it did not answer
        QHash<int, qint64> askedWords; // when a group was updated for them
        QHash<int, bool> onTrial;      // the servers that have them until a test says whether they help; true: an update has given them
        QSet<int> restarted;           // those of them whose connection has begun with these words
        QSet<int> triedInVain;         // their own words are better

        // When updates were last tried. Not saved, so that after a restart a failing subscription is tried once more.
        QHash<int, qint64> attempts;
    };

    GroupUpdater *updater();
}
