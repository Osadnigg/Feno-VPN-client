// FenOsa · 2026-12-23 · GPL-3.0
#include "include/sys/SystemProxy.hpp"

#include <QMutex>
#include <QStandardPaths>

#include "include/sys/ProxyNote.h"
#include "include/sys/RunTool.h"

#include <algorithm>

// There is no one setting on Linux. GNOME's is written on every desktop, since GTK programs and Firefox read it everywhere; KDE has
// one of its own.

namespace {
    QMutex systemProxyMutex;
    bool systemProxyIsOurs = false;

    // What the desktops had before, as their tools write it: {"gnome": {"mode": "'none'", …}, "kde": {"ProxyType": "0", …}}.
    QJsonObject proxyBefore;

    // Where ours leads to.
    QString ourHost;
    QString ourPort;

    struct ProxyCommand {
        QString program;
        QStringList arguments;
    };

    // Empty: not here.
    struct ProxyTools {
        QString gnome;
        QString kde;
    };

    ProxyTools findProxyTools() {
        ProxyTools tools{.gnome = QStandardPaths::findExecutable(QStringLiteral("gsettings")), .kde = {}};
        const auto desktop = qEnvironmentVariable("XDG_CURRENT_DESKTOP").split(u':');
        if (desktop.contains(QStringLiteral("KDE")) || desktop.contains(QStringLiteral("Trinity"))) {
            for (const auto *name : {"kwriteconfig6", "kwriteconfig5", "kwriteconfig"}) {
                if (tools.kde.isEmpty()) tools.kde = QStandardPaths::findExecutable(QString::fromLatin1(name));
            }
        }
        return tools;
    }

    ProxyCommand gnomeSet(const QString &gsettings, const QString &group, const QString &key, const QString &value) {
        return {gsettings, {QStringLiteral("set"), QStringLiteral("org.gnome.system.proxy") + group, key, value}};
    }

    ProxyCommand kdeSet(const QString &kwriteconfig, const QString &key, const QString &value) {
        const QString file = QStandardPaths::writableLocation(QStandardPaths::GenericConfigLocation) + QStringLiteral("/kioslaverc");
        return {kwriteconfig, {QStringLiteral("--file"), file, QStringLiteral("--group"), QStringLiteral("Proxy Settings"),
                               QStringLiteral("--key"), key, value}};
    }

    // Programs of KDE that already run read their file again.
    ProxyCommand kdeReload() {
        return {QStringLiteral("dbus-send"), {QStringLiteral("--type=signal"), QStringLiteral("/KIO/Scheduler"),
                                              QStringLiteral("org.kde.KIO.Scheduler.reparseSlaveConfiguration"), QStringLiteral("string:''")}};
    }

    QList<ProxyCommand> commandsToSet(const ProxyTools &tools, const QString &host, const QString &port) {
        QList<ProxyCommand> commands;
        if (!tools.gnome.isEmpty()) {
            for (const auto *kind : {".http", ".https", ".ftp", ".socks"}) {
                commands << gnomeSet(tools.gnome, QString::fromLatin1(kind), QStringLiteral("host"), host)
                         << gnomeSet(tools.gnome, QString::fromLatin1(kind), QStringLiteral("port"), port);
            }
            commands << gnomeSet(tools.gnome, {}, QStringLiteral("mode"), QStringLiteral("manual"));
        }
        if (!tools.kde.isEmpty()) {
            const QString address = (host.contains(u':') ? u'[' + host + u']' : host) + u' ' + port;
            for (const auto *key : {"httpProxy", "httpsProxy", "ftpProxy"}) {
                commands << kdeSet(tools.kde, QString::fromLatin1(key), QStringLiteral("http://") + address);
            }
            commands << kdeSet(tools.kde, QStringLiteral("socksProxy"), QStringLiteral("socks://") + address)
                     << kdeSet(tools.kde, QStringLiteral("ProxyType"), QStringLiteral("1")) << kdeReload();
        }
        return commands;
    }

    constexpr const char *kGnomeKeys[] = {".http host", ".http port", ".https host", ".https port", ".ftp host", ".ftp port", ".socks host", ".socks port", " mode"};
    constexpr const char *kKdeKeys[] = {"httpProxy", "httpsProxy", "ftpProxy", "socksProxy", "ProxyType"};

    QString answerOf(const QString &program, const QStringList &arguments) {
        QByteArray output;
        return Sys::RunTool(program, arguments, program, &output).isEmpty() ? QString::fromUtf8(output).trimmed() : QString();
    }

    QJsonObject proxyNow(const ProxyTools &tools) {
        QJsonObject gnome, kde;
        if (!tools.gnome.isEmpty()) {
            for (const auto *name : kGnomeKeys) {
                const auto key = QString::fromLatin1(name);
                const auto value = answerOf(tools.gnome, {QStringLiteral("get"), QStringLiteral("org.gnome.system.proxy") + key.section(u' ', 0, 0), key.section(u' ', 1)});
                if (!value.isEmpty()) gnome.insert(key, value);
            }
        }
        if (!tools.kde.isEmpty()) {
            const auto reader = QString(tools.kde).replace(QStringLiteral("kwriteconfig"), QStringLiteral("kreadconfig"));
            const QString file = QStandardPaths::writableLocation(QStandardPaths::GenericConfigLocation) + QStringLiteral("/kioslaverc");
            for (const auto *name : kKdeKeys) {
                const auto key = QString::fromLatin1(name);
                kde.insert(key, answerOf(reader, {QStringLiteral("--file"), file, QStringLiteral("--group"), QStringLiteral("Proxy Settings"), QStringLiteral("--key"), key}));
            }
        }
        return {{QStringLiteral("gnome"), gnome}, {QStringLiteral("kde"), kde}};
    }

    // Whether a desktop still has what commandsToSet() has written there.
    bool isOurs(const QJsonObject &now, const QString &desktop, const QString &host, const QString &port) {
        const auto values = now[desktop].toObject();
        if (desktop == QLatin1String("kde")) {
            const QString address = (host.contains(u':') ? u'[' + host + u']' : host) + u' ' + port;
            return values[QStringLiteral("ProxyType")].toString() == QLatin1String("1") && values[QStringLiteral("httpProxy")].toString() == QStringLiteral("http://") + address;
        }
        return values[QStringLiteral(" mode")].toString() == QLatin1String("'manual'") && values[QStringLiteral(".http host")].toString() == u'\'' + host + u'\''
               && values[QStringLiteral(".http port")].toString() == port;
    }

    // The desktops that the user has given another proxy meanwhile, or none, keep it. Those that do not tell are taken for ours.
    void leaveOut(ProxyTools &tools, const QJsonObject &now, const QString &host, const QString &port) {
        const auto isTaken = [&](const QString &desktop) {
            const auto values = now[desktop].toObject();
            const bool tells = std::ranges::any_of(values.keys(), [&values](const QString &key) { return !values[key].toString().isEmpty(); });
            return tells && !isOurs(now, desktop, host, port);
        };
        if (isTaken(QStringLiteral("gnome"))) tools.gnome.clear();
        if (isTaken(QStringLiteral("kde"))) tools.kde.clear();
    }

    // A proxy of another app on this computer that has been closed since.
    bool isDead(const QJsonObject &values, const QStringList &keys) {
        QStringList addresses;
        for (const auto &key : keys) {
            const auto port = values[key + QStringLiteral(" port")].toString();
            auto address = values[key].toString().isEmpty() ? values[key + QStringLiteral(" host")].toString() + u':' + port : values[key].toString().replace(u' ', u':');
            address.remove(u'\'');
            if (!address.startsWith(u':') && !address.endsWith(QLatin1String(":0"))) addresses << address;
        }
        return Sys::ProxyNote::leadsNowhere(addresses.join(u';'));
    }

    // Without anything known from before it is no proxy at all.
    QList<ProxyCommand> commandsToGiveBack(const ProxyTools &tools, const QJsonObject &before) {
        QList<ProxyCommand> commands;
        if (!tools.gnome.isEmpty()) {
            const auto values = before[QStringLiteral("gnome")].toObject();
            for (const auto *name : kGnomeKeys) {
                const auto key = QString::fromLatin1(name);
                const bool isMode = key == QLatin1String(" mode");
                auto value = values[key].toString(isMode ? QStringLiteral("none") : QString());
                if (value == QLatin1String("'manual'") && isDead(values, {QStringLiteral(".http"), QStringLiteral(".https"), QStringLiteral(".socks")})) value = QStringLiteral("none");
                if (!value.isEmpty()) commands << gnomeSet(tools.gnome, key.section(u' ', 0, 0), key.section(u' ', 1), value);
            }
        }
        if (!tools.kde.isEmpty()) {
            const auto values = before[QStringLiteral("kde")].toObject();
            for (const auto *name : kKdeKeys) {
                const auto key = QString::fromLatin1(name);
                auto value = values[key].toString();
                if (key == QLatin1String("ProxyType") && value == QLatin1String("1")
                    && isDead(values, {QStringLiteral("httpProxy"), QStringLiteral("httpsProxy"), QStringLiteral("socksProxy")})) value = QStringLiteral("0");
                if (key != QLatin1String("ProxyType")) {
                    if (values.contains(key)) commands << kdeSet(tools.kde, key, value);
                } else {
                    commands << kdeSet(tools.kde, key, value.isEmpty() ? QStringLiteral("0") : value);
                }
            }
            commands << kdeReload();
        }
        return commands;
    }

    // One failure does not stop the rest.
    QString runAll(const QList<ProxyCommand> &commands) {
        QStringList problems;
        for (const auto &[program, arguments] : commands) {
            if (const auto problem = Sys::RunTool(program, arguments, program); !problem.isEmpty()) problems << problem;
        }
        return problems.join(QStringLiteral("; "));
    }
}

QString SystemProxy_Apply(const QString &host, int port, const QString &) {
    const QMutexLocker lock(&systemProxyMutex);
    const auto tools = findProxyTools();
    const auto number = QString::number(port);
    const auto commands = commandsToSet(tools, host, number);
    if (commands.isEmpty()) return QStringLiteral("no proxy settings tool was found (gsettings, or kwriteconfig under KDE)");
    if (!systemProxyIsOurs) {
        proxyBefore = proxyNow(tools);
        for (const auto &desktop : {QStringLiteral("gnome"), QStringLiteral("kde")}) {
            if (isOurs(proxyBefore, desktop, host, number)) proxyBefore.remove(desktop); // left over from a crash
        }
    }
    // First the note, then the change: the other way round, a crash between them would leave the setting behind for good.
    Sys::ProxyNote::write({{QStringLiteral("host"), host}, {QStringLiteral("port"), number}, {QStringLiteral("before"), proxyBefore}});
    systemProxyIsOurs = true;
    ourHost = host;
    ourPort = number;
    return runAll(commands);
}

QString SystemProxy_Clear() {
    const QMutexLocker lock(&systemProxyMutex);
    if (!systemProxyIsOurs) return {};
    auto tools = findProxyTools();
    leaveOut(tools, proxyNow(tools), ourHost, ourPort);
    const auto problems = runAll(commandsToGiveBack(tools, proxyBefore));
    if (!problems.isEmpty()) return problems;
    systemProxyIsOurs = false;
    proxyBefore = {};
    Sys::ProxyNote::remove();
    return {};
}

void SystemProxy_RecoverAfterCrash() {
    const QMutexLocker lock(&systemProxyMutex);
    const auto note = Sys::ProxyNote::take();
    const auto host = note[QStringLiteral("host")].toString(), port = note[QStringLiteral("port")].toString();
    if (host.isEmpty()) return;
    auto tools = findProxyTools();
    const auto now = proxyNow(tools);
    if (!isOurs(now, QStringLiteral("gnome"), host, port)) tools.gnome.clear();
    if (!isOurs(now, QStringLiteral("kde"), host, port)) tools.kde.clear();
    runAll(commandsToGiveBack(tools, note[QStringLiteral("before")].toObject()));
}
