// FenOsa · 2026-12-30 · GPL-3.0
#include "include/subscription/SavedWay.h"

#include "include/base/UserLog.h"
#include "include/database/DatabaseManager.h"
#include "include/database/GroupsRepo.h"
#include "include/database/ProfilesRepo.h"
#include "include/database/SettingsRepo.h"
#include "include/database/entities/Group.h"
#include "include/engine/Lifecycle.h"
#include "include/engine/tests/TestTarget.h"
#include "include/subscription/ServerOrder.h"

#include <QDeadlineTimer>
#include <QHash>
#include <QMutex>
#include <QMutexLocker>
#include <QObject>
#include <QSet>
#include <QThread>

#include <algorithm>
#include <chrono>

namespace Subscription {
    namespace {
        using namespace std::chrono_literals;

        QMutex lock;
        QHash<QString, QDeadlineTimer> hosts;
        int helped = -1; // the server that helped last

        // Those that lead nowhere else, choose among others, or need a program of their own.
        bool canCarry(const QString &type) {
            static const QSet<QString> others{QStringLiteral("direct"), QStringLiteral("autoselector"), QStringLiteral("tailscale"), QStringLiteral("extracore")};
            return !others.contains(type);
        }

        QList<std::shared_ptr<Configs::Profile>> candidates() {
            const auto &profiles = Configs::dataManager->profilesRepo;
            const auto &groups = Configs::dataManager->groupsRepo;
            QHash<int, bool> usable;
            QList<KnownServer> known;
            for (const auto &brief : profiles->GetProfileBriefs(profiles->GetAllProfileIds())) {
                if (!canCarry(brief.type)) continue;
                if (!usable.contains(brief.gid)) {
                    const auto group = groups->GetGroup(brief.gid);
                    usable[brief.gid] = group != nullptr && !group->archive;
                }
                if (usable[brief.gid]) known.append({brief.id, brief.gid, brief.latency});
            }

            QMutexLocker locker(&lock);
            int last = helped;
            locker.unlock();
            if (last < 0) last = Engine::Lifecycle::ResumeTargetId();
            if (last < 0) last = Configs::Settings().remember_id;

            constexpr qsizetype enough = 12; // they share one box, and one by one they are asked within the time that the core has
            QList<std::shared_ptr<Configs::Profile>> chosen;
            for (const int id : ServersToTry(known, last, enough)) {
                if (const auto profile = profiles->GetProfile(id); profile != nullptr && profile->outbound != nullptr) chosen << profile;
            }
            return chosen;
        }

        // Right after the start of the program the core may still be on its way.
        bool isCoreThere() {
            QDeadlineTimer patience(10s);
            while (!API::defaultClient || !API::defaultClient->IsConnected()) {
                if (patience.hasExpired()) return false;
                QThread::msleep(100);
            }
            return true;
        }
    }

    SavedAnswer AskThroughSaved(const libcore::SubscriptionReq &request) {
        SavedAnswer answer;
        const auto servers = candidates();
        if (servers.isEmpty() || !isCoreThere()) return answer;
        auto boxes = Engine::Measuring::BoxesFor(servers);
        if (!boxes.error.isEmpty()) {
            LogForUser(boxes.error);
            return answer;
        }
        // Whole configurations have a box each. All the others share one, so that comes first.
        std::ranges::stable_partition(boxes.targets, [](const Engine::Measuring::TestTarget &box) { return box.onlyProfile < 0; });
        constexpr qsizetype most = 3;
        for (const auto &box : boxes.targets.first(std::min(most, boxes.targets.size()))) {
            answer.asked += static_cast<int>(box.everyProfile().size());
            auto question = request;
            box.describeTo(question);
            answer.response = API::defaultClient->FetchSubscription(question);
            if (answer.response.status.value_or(0) == 0) continue;
            const int id = box.profileOf(answer.response.outbound_tag.value_or(std::string()));
            if (const auto profile = Configs::dataManager->profilesRepo->GetProfile(id)) answer.server = profile->outbound->name;
            const QMutexLocker locker(&lock);
            helped = id;
            return answer;
        }
        return answer;
    }

    bool NeedsSavedWay(const QString &host) {
        const QMutexLocker locker(&lock);
        const auto until = hosts.constFind(host);
        return until != hosts.constEnd() && !until->hasExpired();
    }

    void SetNeedsSavedWay(const QString &host, bool needs) {
        const QMutexLocker locker(&lock);
        if (needs) hosts.insert(host, QDeadlineTimer(10min));
        else hosts.remove(host);
    }
}
