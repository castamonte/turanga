// web/static/pagination.js
//
// Подбирает количество книг на странице под высоту окна: страница должна
// занимать примерно 3 экрана. Сервер отдаёт текущие total/current/per_page
// в data-атрибутах body, а ссылки пагинации уже содержат per_page, поэтому
// после однократной подстройки дальнейшие переходы не требуют пересчёта.

(function () {
    'use strict';

    var MIN_PER_PAGE = 6;
    var MAX_PER_PAGE = 240;
    var TARGET_SCREENS = 3;
    var SCROLL_KEY = 'turanga:pagination:scroll';
    var VISITED_KEY = 'turanga:pagination:visited';
    var RESIZE_DELAY = 400;

    var resizeTimer = null;

    function clamp(value, min, max) {
        return Math.min(max, Math.max(min, value));
    }

    function readNumberAttribute(name) {
        var value = parseInt(document.body.getAttribute(name), 10);
        return isNaN(value) ? 0 : value;
    }

    // Карточки могут лежать в нескольких .books-grid (страница автора).
    function collectCards() {
        var grids = document.querySelectorAll('.books-grid');
        var cards = [];
        for (var i = 0; i < grids.length; i++) {
            for (var j = 0; j < grids[i].children.length; j++) {
                cards.push(grids[i].children[j]);
            }
        }
        return cards;
    }

    function measureState() {
        var total = readNumberAttribute('data-page-total');
        var current = readNumberAttribute('data-page-current') || 1;
        var perPage = readNumberAttribute('data-page-per');
        if (total <= 0 || perPage <= 0) {
            return null;
        }

        var cards = collectCards();
        if (cards.length === 0) {
            return null;
        }

        var card = cards[0];
        var grid = card.parentElement;
        var gridStyle = window.getComputedStyle(grid);
        var cardRect = card.getBoundingClientRect();
        var gridRect = grid.getBoundingClientRect();
        if (cardRect.width <= 0 || cardRect.height <= 0) {
            return null;
        }

        // В ряду высота определяется самой высокой карточкой, поэтому берём
        // максимум, а не высоту первой попавшейся.
        var cardHeight = cardRect.height;
        for (var i = 1; i < cards.length; i++) {
            var height = cards[i].getBoundingClientRect().height;
            if (height > cardHeight) {
                cardHeight = height;
            }
        }

        var gap = parseFloat(gridStyle.rowGap || gridStyle.gap) || 0;
        var paddingLeft = parseFloat(gridStyle.paddingLeft) || 0;
        var paddingRight = parseFloat(gridStyle.paddingRight) || 0;
        var contentWidth = gridRect.width - paddingLeft - paddingRight;
        var columns = Math.max(1, Math.round((contentWidth + gap) / (cardRect.width + gap)));

        // Высота, доступная под сетку: окно минус шапка и небольшой запас
        // на отступы/пагинацию.
        var header = document.querySelector('.header');
        var headerHeight = header ? header.getBoundingClientRect().height : 0;
        var availableHeight = window.innerHeight - headerHeight - 80;
        if (availableHeight < cardHeight) {
            availableHeight = window.innerHeight;
        }

        var rowHeight = cardHeight + gap;
        var rowsPerScreen = Math.max(1, Math.floor(availableHeight / rowHeight));
        var targetRows = Math.max(1, Math.round(rowsPerScreen * TARGET_SCREENS));
        var desired = clamp(columns * targetRows, MIN_PER_PAGE, MAX_PER_PAGE);
        desired = Math.min(desired, total);

        return {
            total: total,
            current: current,
            perPage: perPage,
            desired: desired
        };
    }

    function buildTargetUrl(state) {
        var firstIndex = (state.current - 1) * state.perPage;
        var targetPage = Math.floor(firstIndex / state.desired) + 1;
        var lastPage = Math.max(1, Math.ceil(state.total / state.desired));
        if (targetPage > lastPage) {
            targetPage = lastPage;
        }

        var url = new URL(window.location.href);
        url.searchParams.set('per_page', String(state.desired));
        if (targetPage > 1) {
            url.searchParams.set('page', String(targetPage));
        } else {
            url.searchParams.delete('page');
        }
        return url;
    }

    // Защита от зацикливания, если из-за скроллбара или изменения окна
    // вычисленный размер прыгает между двумя значениями.
    function adjustmentBlocked(target) {
        var now = Date.now();
        var visited = [];
        try {
            visited = JSON.parse(sessionStorage.getItem(VISITED_KEY) || '[]');
        } catch (e) {
            visited = [];
        }
        if (!Array.isArray(visited)) {
            visited = [];
        }

        visited = visited.filter(function (entry) {
            return entry && typeof entry.href === 'string' && now - entry.ts < 5000;
        });

        for (var i = 0; i < visited.length; i++) {
            if (visited[i].href === target) {
                try {
                    sessionStorage.setItem(VISITED_KEY, JSON.stringify(visited));
                } catch (e) {
                    // sessionStorage может быть недоступен — тогда просто
                    // продолжаем без защиты.
                }
                return true;
            }
        }

        visited.push({ href: target, ts: now });
        try {
            sessionStorage.setItem(VISITED_KEY, JSON.stringify(visited));
        } catch (e) {
            // Ничего не делаем.
        }
        return false;
    }

    function maybeAdjust() {
        var state = measureState();
        if (!state) {
            return;
        }

        // Размер уже совпадает — перерисовка не нужна.
        if (state.desired === state.perPage) {
            return;
        }

        // Все книги уже помещаются на одну страницу с текущим и с желаемым
        // размером — дробить нечего.
        if (state.total <= state.perPage && state.total <= state.desired) {
            return;
        }

        var target = buildTargetUrl(state);
        if (target.href === window.location.href) {
            return;
        }
        if (adjustmentBlocked(target.href)) {
            return;
        }

        try {
            sessionStorage.setItem(SCROLL_KEY, JSON.stringify({
                href: target.href,
                scrollY: window.scrollY || window.pageYOffset || 0
            }));
        } catch (e) {
            // Без сохранения позиции тоже работает.
        }

        window.location.replace(target.href);
    }

    function restoreScroll() {
        var raw = null;
        try {
            raw = sessionStorage.getItem(SCROLL_KEY);
        } catch (e) {
            return;
        }
        if (!raw) {
            return;
        }

        var saved = null;
        try {
            saved = JSON.parse(raw);
            sessionStorage.removeItem(SCROLL_KEY);
        } catch (e) {
            return;
        }
        if (!saved || typeof saved.scrollY !== 'number') {
            return;
        }

        var savedUrl = null;
        try {
            savedUrl = new URL(saved.href);
        } catch (e) {
            return;
        }
        if (savedUrl.pathname + savedUrl.search !== window.location.pathname + window.location.search) {
            return;
        }

        window.scrollTo(0, saved.scrollY);
    }

    function init() {
        restoreScroll();
        window.setTimeout(maybeAdjust, 0);
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }

    window.addEventListener('resize', function () {
        if (resizeTimer) {
            window.clearTimeout(resizeTimer);
        }
        resizeTimer = window.setTimeout(maybeAdjust, RESIZE_DELAY);
    });
})();
