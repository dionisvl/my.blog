<?php

declare(strict_types=1);

namespace DoctrineMigrations;

use Doctrine\DBAL\Platforms\PostgreSQLPlatform;
use Doctrine\DBAL\Schema\Schema;
use Doctrine\Migrations\AbstractMigration;

final class Version20261202200000 extends AbstractMigration
{
    public function getDescription(): string
    {
        return 'Legal documents (Markdown per slug and locale), seeded with the privacy policy';
    }

    public function up(Schema $schema): void
    {
        $this->abortIf(
            !$this->connection->getDatabasePlatform() instanceof PostgreSQLPlatform,
            'This migration targets PostgreSQL only.',
        );

        $this->addSql(<<<'SQL'
            CREATE TABLE legal_documents (
                slug VARCHAR(64) NOT NULL,
                locale VARCHAR(8) NOT NULL,
                title VARCHAR(300) NOT NULL,
                body_md TEXT NOT NULL,
                version INT DEFAULT 1 NOT NULL,
                updated_at TIMESTAMP(0) WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP NOT NULL,
                PRIMARY KEY (slug, locale)
            )
            SQL);

        // The policy text published on /privacy until now, with its original date.
        $insert = 'INSERT INTO legal_documents (slug, locale, title, body_md, updated_at) VALUES (?, ?, ?, ?, ?)';
        $updatedAt = '2026-12-02 12:00:00+03';

        $this->addSql($insert, ['privacy', 'ru', 'Политика конфиденциальности', implode("\n\n", [
            'Сайт не собирает персональные данные сверх технического минимума, описанного ниже. Читателям не нужна регистрация, на сайте нет форм обратной связи и подписки, нет аналитики и рекламных трекеров.',
            'Комментарии анонимны: хранятся текст комментария, статья, к которой он относится, и статус модерации, без имени, e-mail и IP-адреса. Пожалуйста, не указывайте в комментариях личные данные.',
            'Лайки: чтобы отменить повторное нажатие, мы храним хеш статьи и IP-адреса с секретным ключом (не сам адрес) около суток: задача очистки каждые 10 минут стирает хеши старше 24 часов. Других данных об устройстве не сохраняем.',
            'IP-адрес используется только для доставки страниц и защиты от злоупотреблений (ограничение частоты запросов). Чтобы выбрать адрес с www или без, страна определяется по локальной базе на нашем сервере, без внешних сервисов. В наши журналы доступа IP не записывается.',
            'Cookies только технические: выбор языка, защита от повторных переадресаций между адресами сайта и сессия администратора. Они живут до 24 часов, кроме сессии администратора.',
            'Серверы находятся в России. Адрес без www (web3main.pro) обслуживается через Cloudflare, который получает ваш IP-адрес в составе запроса; www.web3main.pro обслуживается напрямую. Шрифты и иконки отдаются с нашего сервера.',
            'Связь: [info@web3main.pro](mailto:info@web3main.pro) или [Telegram](https://t.me/+17JT99yABvI0OGZi)',
        ]), $updatedAt]);

        $this->addSql($insert, ['privacy', 'en', 'Privacy Policy', implode("\n\n", [
            'The site collects no personal data beyond the technical minimum described below. Readers do not register, there are no contact or newsletter forms, and there are no analytics or advertising trackers.',
            'Comments are anonymous: we store the comment text, the article it belongs to and its moderation status, without your name, e-mail or IP address. Please do not include personal data in a comment.',
            'Likes: to undo a repeated click, we keep a keyed hash of the article and your IP address (not the address itself) for about a day: a cleanup job erases hashes older than 24 hours every 10 minutes. Nothing else about your device is stored.',
            'Your IP address is used only to deliver pages and to protect the site from abuse (rate limiting). To pick the www or non-www address, the country is looked up in a local database on our server, without external services. The IP is not written to our access logs.',
            'Cookies are technical only: your language choice, a guard against repeated redirects between the site addresses, and the administrator session. They last up to 24 hours, except the administrator session.',
            'The servers are in Russia. The address without www (web3main.pro) is served through Cloudflare, which receives your IP address as part of the request; www.web3main.pro is served directly. Fonts and icons are served from our own server.',
            'Contact: [info@web3main.pro](mailto:info@web3main.pro) or [Telegram](https://t.me/+17JT99yABvI0OGZi)',
        ]), $updatedAt]);
    }

    public function down(Schema $schema): void
    {
        $this->addSql('DROP TABLE legal_documents');
    }
}
