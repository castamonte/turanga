// web/static/load-more.js
//
// Главный каталог без номеров страниц: показываются первые ~5 рядов обложек,
// кнопка «Ещё» подгружает ещё ~5 рядов. Сервер отдаёт только карточки книг
// (format=fragment&offset=...&limit=...), страница не перезагружается.

(function () {
    'use strict';

    var INITIAL_ROWS = 5;
    var MORE_ROWS = 5;
    var FALLBACK_COLUMNS = 5;

    var grid = document.getElementById('catalog-books-grid');
    var button = document.getElementById('load-more-books');
    var status = document.getElementById('load-more-status');

    if (!grid || !button) {
        return;
    }

    var total = readNumber('data-page-total');
    var initialOffset = (Math.max(1, readNumber('data-page-current') || 1) - 1) * (readNumber('data-page-per') || 0);
    if (initialOffset < 0) {
        initialOffset = 0;
    }
    var nextOffset = initialOffset;
    var busy = false;

    function readNumber(name) {
        var value = parseInt(document.body.getAttribute(name), 10);
        return isNaN(value) ? 0 : value;
    }

    function cards() {
        var result = [];
        for (var i = 0; i < grid.children.length; i++) {
            if (grid.children[i].classList && grid.children[i].classList.contains('book-card-wrapper')) {
                result.push(grid.children[i]);
            }
        }
        return result;
    }

    function shownCount() {
        return cards().length;
    }

    // Число колонок сетки определяется по ширине уже отрисованной карточки.
    function columnCount() {
        var existing = cards();
        if (existing.length === 0) {
            return FALLBACK_COLUMNS;
        }

        var cardRect = existing[0].getBoundingClientRect();
        if (cardRect.width <= 0) {
            return FALLBACK_COLUMNS;
        }

        var style = window.getComputedStyle(grid);
        var gap = parseFloat(style.columnGap || style.gap) || 0;
        var paddingLeft = parseFloat(style.paddingLeft) || 0;
        var paddingRight = parseFloat(style.paddingRight) || 0;
        var contentWidth = grid.getBoundingClientRect().width - paddingLeft - paddingRight;
        if (contentWidth <= 0) {
            return FALLBACK_COLUMNS;
        }
        return Math.max(1, Math.round((contentWidth + gap) / (cardRect.width + gap)));
    }

    function fragmentUrl(offset, limit) {
        var url = new URL(window.location.href);
        url.searchParams.set('format', 'fragment');
        url.searchParams.set('offset', String(offset));
        url.searchParams.set('limit', String(limit));
        url.searchParams.delete('page');
        url.searchParams.delete('per_page');
        return url.toString();
    }

    function parseFragment(html) {
        var holder = document.createElement('div');
        holder.innerHTML = html;
        return holder.querySelectorAll('.book-card-wrapper');
    }

    function appendCards(nodeList) {
        for (var i = 0; i < nodeList.length; i++) {
            grid.appendChild(nodeList[i]);
        }
    }

    function setStatus() {
        if (status && total > 0) {
            var n = nextOffset;
            if (n > total) {
                n = total;
            }
            status.textContent = 'Показано ' + n + ' из ' + total;
        }
    }

    function updateControls() {
        setStatus();
        var hasMore = total > 0 && nextOffset < total;
        button.hidden = !hasMore;
        if (!busy) {
            button.disabled = false;
            button.textContent = 'Ещё';
        }
    }

    // Сервер отдаёт страницу книг целиком; оставляем первые ~5 рядов, чтобы
    // не показывать слишком много сразу. Лишние удаляем из DOM — при нажатии
    // «Ещё» они будут запрошены снова с правильного смещения.
    function trimToInitialRows() {
        if (total <= 0) {
            nextOffset = initialOffset + shownCount();
            return;
        }
        var target = columnCount() * INITIAL_ROWS;
        if (target < 1) {
            target = shownCount();
        }
        var existing = cards();
        if (target < existing.length) {
            for (var i = target; i < existing.length; i++) {
                grid.removeChild(existing[i]);
            }
        }
        nextOffset = initialOffset + shownCount();
    }

    function loadMore() {
        if (busy) {
            return;
        }
        var offset = nextOffset;
        if (total > 0 && offset >= total) {
            updateControls();
            return;
        }

        var limit = columnCount() * MORE_ROWS;
        if (limit < 1) {
            limit = MORE_ROWS;
        }
        if (total > 0) {
            var remaining = total - offset;
            if (remaining <= 0) {
                updateControls();
                return;
            }
            if (limit > remaining) {
                limit = remaining;
            }
        }

        busy = true;
        button.disabled = true;
        button.textContent = 'Загрузка…';

        var request = new XMLHttpRequest();
        request.open('GET', fragmentUrl(offset, limit), true);
        request.setRequestHeader('X-Requested-With', 'XMLHttpRequest');
        request.onreadystatechange = function () {
            if (request.readyState !== 4) {
                return;
            }
            busy = false;
            if (request.status < 200 || request.status >= 300) {
                if (status) {
                    status.textContent = 'Не удалось загрузить книги. Попробуйте ещё раз.';
                }
                button.disabled = false;
                button.textContent = 'Ещё';
                return;
            }

            // Сервер должен вернуть именно фрагмент карточек. Если заголовка
            // нет, значит запущена старая сборка turanga, которая отдаёт всю
            // страницу с первой страницы — иначе получились бы дубли.
            if (request.getResponseHeader('X-Turanga-Catalog-Fragment') !== '1') {
                if (status) {
                    status.textContent = 'Сервер не поддерживает догрузку. Перезапустите turanga и обновите страницу.';
                }
                button.disabled = false;
                button.textContent = 'Ещё';
                return;
            }

            var newCards = parseFragment(request.responseText);
            if (newCards.length === 0) {
                nextOffset = total;
                updateControls();
                return;
            }

            var added = newCards.length;
            appendCards(newCards);
            nextOffset = offset + added;
            if (total > 0 && nextOffset > total) {
                nextOffset = total;
            }
            updateControls();
        };
        request.send();
    }

    button.addEventListener('click', loadMore);

    function init() {
        // Небольшая задержка, чтобы браузер успел рассчитать размеры сетки.
        window.setTimeout(function () {
            trimToInitialRows();
            updateControls();
        }, 0);
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
