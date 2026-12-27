// FenOsa · 2026-12-23 · GPL-3.0
#pragma once

#include "include/subscription/GroupDiff.h"

#include <QByteArray>
#include <QHash>
#include <QList>

#include <memory>

namespace Configs {
    class Profile;
}

namespace Subscription {
    // Digests by which servers are told apart: of all the settings, and of only those that make it the same server.
    QByteArray ContentOf(const Configs::Profile &server);
    QByteArray IdentityOf(const Configs::Profile &server);

    // Puts the servers of a document into a group. A subscription may bring many thousands, so they are written in portions and
    // only a little about each one is remembered. Those that are compared with the servers of the group wait in memory instead: what
    // changes only the settings of an old row must never be on the list next to it.
    class ServerIntake {
    public:
        // Group -1 is the one the window shows. Servers that `known` has already are not added again.
        explicit ServerIntake(int gid, GroupDiff *known = nullptr) : gid(gid), known(known) {}

        // content: ContentOf(server), if the caller has worked it out.
        void add(const std::shared_ptr<Configs::Profile> &server, QByteArray content = {});

        // Writes what is still in memory. Not for servers that were compared.
        void store();
        // Writes those that are new in this order of a comparison, and puts their rows in place of their numbers. The group does not list
        // them yet. False: none is written.
        bool storeNew(QList<int> &order);
        // One that was compared, by its number.
        [[nodiscard]] std::shared_ptr<Configs::Profile> waiting(int number) const { return held.value(number); }
        // The same as the last step: the new servers also take their places if the group is kept sorted.
        void finish();

        [[nodiscard]] const QList<ArrivedServer> &servers() const { return arrived; }

        // Those that are in the database.
        [[nodiscard]] QList<int> ids() const;
        [[nodiscard]] qsizetype count() const; // and those that wait

    private:
        int gid;
        GroupDiff *known;
        QList<ArrivedServer> arrived;
        QList<std::shared_ptr<Configs::Profile>> portion;
        QList<qsizetype> places; // of the portion's servers in `arrived`
        QList<int> added;
        QHash<int, std::shared_ptr<Configs::Profile>> held;
        int target = -1;
    };
}
