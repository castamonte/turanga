// web/static/request-scripts.js

// Обернем код в функцию, чтобы избежать глобальных переменных
(function() {
    'use strict';

    // --- Переменные ---
    let isPollingForResponses = false; // Флаг для предотвращения множественных опросов

    // --- Функции ---

    // Функция для показа сообщения об успехе
    function showSuccessMessage(message) {
        // Создаем элемент для сообщения
        const alertDiv = document.createElement('div');
        alertDiv.className = 'alert alert-success alert-dismissible fade show';
        alertDiv.role = 'alert';
        alertDiv.innerHTML = `
            ${message}
            <button type="button" class="btn-close" data-bs-dismiss="alert" aria-label="Close"></button>
        `;
        alertDiv.style.marginTop = '10px'; // Добавим немного отступа

        // Добавляем сообщение в начало страницы
        const container = document.querySelector('.container');
        if (container) {
            // Вставляем после первого дочернего элемента или в начало, если его нет
            if (container.firstChild) {
                container.insertBefore(alertDiv, container.firstChild);
            } else {
                container.appendChild(alertDiv);
            }

            // Автоматически скрываем сообщение через 3 секунды
            setTimeout(() => {
                if (alertDiv.parentNode) {
                    // Проверяем, доступен ли Bootstrap
                    if (typeof bootstrap !== 'undefined' && bootstrap.Alert) {
                        const bsAlert = new bootstrap.Alert(alertDiv);
                        bsAlert.close();
                    } else {
                        // Если Bootstrap недоступен, просто удаляем элемент
                        alertDiv.remove();
                    }
                }
            }, 2000);
        }
    }

    // Функция для показа сообщения об ошибке
    function showErrorMessage(message) {
        // Создаем элемент для сообщения об ошибке
        const alertDiv = document.createElement('div');
        alertDiv.className = 'alert alert-danger alert-dismissible fade show';
        alertDiv.role = 'alert';
        alertDiv.innerHTML = `
            ${message}
            <button type="button" class="btn-close" data-bs-dismiss="alert" aria-label="Close"></button>
        `;
        alertDiv.style.marginTop = '10px'; // Добавим немного отступа

        // Добавляем сообщение в начало страницы
        const container = document.querySelector('.container');
        if (container) {
            if (container.firstChild) {
                container.insertBefore(alertDiv, container.firstChild);
            } else {
                container.appendChild(alertDiv);
            }

            // Автоматически скрываем сообщение через 5 секунд
            setTimeout(() => {
                if (alertDiv.parentNode) {
                    if (typeof bootstrap !== 'undefined' && bootstrap.Alert) {
                        const bsAlert = new bootstrap.Alert(alertDiv);
                        bsAlert.close();
                    } else {
                        alertDiv.remove();
                    }
                }
            }, 5000);
        }
    }


    // Функция для добавления в черный список
    function addToBlacklist(fileHash, pubkey) {
        if (!fileHash && !pubkey) {
            alert('Нет данных для добавления в черный список');
            return;
        }

        // Подтверждение действия
        let message = 'Добавить в черный список:\n';
        if (fileHash) message += `- FileHash: ${fileHash.substring(0, 8)}...\n`;
        if (pubkey) message += `- Pubkey: ${pubkey.substring(0, 8)}...`;

        if (!confirm(message)) {
            return;
        }

        // Отправляем запрос на сервер
        fetch('/blacklist/add', {
            method: 'POST',
            headers: {
                'Content-Type': 'application/json',
            },
            body: JSON.stringify({
                file_hash: fileHash,
                pubkey: pubkey
            })
        })
        .then(response => response.json())
        .then(data => {
            if (data.success) {
                alert('Добавлено в черный список');
                // Можно обновить страницу или скрыть элемент
                // location.reload(); // Закомментировано, чтобы не было неожиданного обновления
                showSuccessMessage('Добавлено в черный список');
            } else {
                alert('Ошибка: ' + (data.error || 'Неизвестная ошибка от сервера'));
            }
        })
        .catch(error => {
            console.error('Error adding to blacklist:', error);
            alert('Ошибка добавления в черный список: ' + error.message);
        });
    }

    // Функция для копирования хеша в буфер обмена
    function copyFileHashToClipboard(fileHash) {
        if (!fileHash) {
            console.warn("FileHash is empty, nothing to copy.");
            return;
        }

        navigator.clipboard.writeText(fileHash).then(() => {
            // Визуальная обратная связь
            showSuccessMessage(`Хеш ${fileHash.substring(0, 8)}... скопирован в буфер обмена.`);
            //console.log(`FileHash ${fileHash} copied to clipboard.`);
        }).catch(err => {
            console.error('Failed to copy FileHash: ', err);
            // Попробуем альтернативный метод для старых браузеров
            const textArea = document.createElement("textarea");
            textArea.value = fileHash;
            // Избегаем прокрутки окна просмотра
            textArea.style.top = "0";
            textArea.style.left = "0";
            textArea.style.position = "fixed";
            textArea.style.opacity = "0";
            document.body.appendChild(textArea);
            textArea.focus();
            textArea.select();
            try {
                const successful = document.execCommand('copy');
                if (successful) {
                    showSuccessMessage(`Хеш ${fileHash.substring(0, 8)}... скопирован в буфер обмена (альтернативный метод).`);
                    //console.log(`FileHash ${fileHash} copied to clipboard (fallback).`);
                } else {
                    throw new Error('Copy command failed');
                }
            } catch (err2) {
                console.error('Fallback: Oops, unable to copy', err2);
                alert(`Не удалось скопировать хеш: ${fileHash}`);
            } finally {
                document.body.removeChild(textArea);
            }
        });
    }

    // Функция для перехода на страницу деталей локальной книги
    function goToLocalBook(bookHash) {
        if (!bookHash) {
            console.warn("Book hash is missing, cannot navigate.");
            alert("Идентификатор файла книги не найден.");
            return;
        }
        // URL страницы деталей книги /book/{file_hash}
        const url = `/book/${encodeURIComponent(bookHash)}`; // <-- Используем bookHash
        //console.log(`Navigating to local book page: ${url}`);
        window.location.href = url;
    }

    // Функция для скачивания книги через I2P
    function downloadBookFromI2P(fileHash, title) {
        if (!fileHash) {
            console.warn("FileHash is missing, cannot download.");
            showErrorMessage("Невозможно скачать: отсутствует идентификатор файла.");
            return;
        }

        // Показываем индикатор загрузки (необязательно)
        // Найдем кнопку, соответствующую этой книге, и изменим её
        const buttons = document.querySelectorAll('.i2p-download-btn[data-filehash="' + fileHash + '"]');
        buttons.forEach(button => {
            button.innerHTML = '<i class="fas fa-spinner fa-spin"></i>';
            button.disabled = true;
            button.title = 'Скачивание...';
        });

        // Отправляем POST-запрос на сервер
        fetch('/request/download-from-i2p', {
            method: 'POST',
            headers: {
                'Content-Type': 'application/x-www-form-urlencoded',
            },
            body: 'file_hash=' + encodeURIComponent(fileHash)
        })
        .then(response => {
            if (!response.ok) {
                return response.json().then(errData => {
                    throw new Error(errData.message || `HTTP error! status: ${response.status}`);
                });
            }
            return response.json();
        })
        .then(data => {
            console.log('Book downloaded successfully:', data);
            // Показываем сообщение об успехе
            showSuccessMessage(`Книга "${title}" успешно скачана и добавлена в библиотеку.`);
            // Обновляем страницу или элемент (опционально)
            // location.reload(); // Можно обновить страницу, чтобы обновились статусы книг
            // Лучше обновить статус конкретной книги, но это сложнее без React/Vue.
            // Пока просто обновим страницу.
            setTimeout(() => {
                location.reload();
            }, 1000);
        })
        .catch(error => {
            console.error('Error downloading book:', error);
            // Показываем сообщение об ошибке
            showErrorMessage(`Ошибка при скачивании книги "${title}": ${error.message}`);
        })
        .finally(() => {
            // Восстанавливаем кнопку
            buttons.forEach(button => {
                button.innerHTML = '<i class="fas fa-download"></i>';
                button.disabled = false;
                button.title = 'Скачать книгу через I2P';
            });
        });
    }


    // Функция для периодической проверки обновлений ответов Nostr
    // с коротким интервалом и ограниченным числом попыток
    function checkForQuickNostrResponses(maxChecks = 15, interval = 2000) {
        // --- ИЗМЕНЕНИЯ В НАЧАЛЕ ФУНКЦИИ ---
        if (isPollingForResponses) {
            console.log("Опрос ответов Nostr уже запущен, пропускаем новый запуск.");
            return; // Не запускаем новый опрос, если уже идет
        }
        isPollingForResponses = true; // Устанавливаем флаг
        console.log("Запуск опроса ответов Nostr...");
        // --- КОНЕЦ ИЗМЕНЕНИЙ ---

        let checks = 0;
        const checkInterval = setInterval(() => {
            checks++;
            console.log(`Проверка ответов Nostr, попытка ${checks}/${maxChecks}`);
            
            fetch('/request/response-count')
                .then(response => {
                    if (!response.ok) {
                        throw new Error(`HTTP error! status: ${response.status}`);
                    }
                    return response.json();
                })
                .then(data => {
                    // Проверяем, есть ли ошибка авторизации
                    if (data.error === "Unauthorized") {
                        console.log("Пользователь не авторизован, останавливаем опрос");
                        clearInterval(checkInterval);
                        isPollingForResponses = false; // Сбрасываем флаг
                        return;
                    }
                    
                    // Проверяем, есть ли ответы (count > 0)
                    if (data.count > 0) {
                        console.log(`Получены ответы на Nostr запрос! Количество: ${data.count}`);
                        clearInterval(checkInterval);
                        isPollingForResponses = false; // Сбрасываем флаг
                        
                        showSuccessMessage(`Получены ответы на запрос! Обновляем страницу...`);
                        
                        setTimeout(() => {
                            location.reload();
                        }, 1500);
                        
                    } else if (checks >= maxChecks) {
                        console.log("Максимальное количество проверок достигнуто, ответы не получены");
                        clearInterval(checkInterval);
                        isPollingForResponses = false; // Сбрасываем флаг
                        // Можно показать уведомление, что ответы не получены быстро
                        // showInfoMessage("Ответы на запрос не получены быстро. Проверьте позже.");
                    } else {
                        console.log("Ответы пока не получены, продолжаем ожидание...");
                    }
                })
                .catch(error => {
                    console.error('Ошибка при проверке ответов Nostr:', error);
                    clearInterval(checkInterval);
                    isPollingForResponses = false; // Сбрасываем флаг при ошибке
                    // Можно показать ошибку пользователю
                    // showErrorMesage("Ошибка при проверке ответов: " + error.message);
                });
        }, interval);
    }

    // Функция для проверки быстрых ответов при загрузке страницы /request,
    // если в URL есть параметр ?check_new=1
    function checkForNewResponsesOnPageLoad() {
        // Проверяем, есть ли в URL параметр ?check_new=1
        const urlParams = new URLSearchParams(window.location.search);
        const shouldCheck = urlParams.get('check_new') === '1';

        if (shouldCheck) {
            console.log("Обнаружен параметр ?check_new=1, запускаем опрос новых ответов.");

            // УДАЛЯЕМ ПАРАМЕТР ИЗ URL
            // Это важно, чтобы при F5 он не срабатывал снова.
            // Создаем новый URL без параметра check_new
            const newUrl = new URL(window.location);
            newUrl.searchParams.delete('check_new');
            // Используем replaceState, чтобы не создать новую запись в истории
            window.history.replaceState({}, '', newUrl);
            console.log("Параметр ?check_new=1 удален из URL.");

            // Небольшая задержка перед запуском опроса, чтобы страница полностью загрузилась
            setTimeout(() => {
                // Используем существующую функцию опроса
                checkForQuickNostrResponses(15, 2000); // 15 попыток по 2 секунды = 30 секунд
            }, 1000); // 1 секунда задержки
        } else {
            console.log("Параметр ?check_new=1 не найден, опрос не запускаем.");
        }
    }

    // Назначаем обработчики после загрузки страницы
    document.addEventListener('DOMContentLoaded', function() {
        //console.log("Инициализация скриптов страницы запросов Nostr");
        
        // Назначаем обработчики для кнопок черного списка
        document.querySelectorAll('.blacklist-btn').forEach(button => {
            button.addEventListener('click', function() {
                const fileHash = this.getAttribute('data-filehash');
                const pubkey = this.getAttribute('data-pubkey');
                addToBlacklist(fileHash, pubkey);
            });
        });

        // Назначаем обработчики для кликов по галочкам локальных книг
        document.querySelectorAll('.local-book-link').forEach(span => {
            span.addEventListener('click', function() {
                const bookHash = this.getAttribute('data-book-hash'); // <-- Используем data-book-hash
                // Убедимся, что bookHash - это строка
                if (bookHash && typeof bookHash === 'string' && bookHash.trim() !== '') {
                    goToLocalBook(bookHash); // <-- Передаём bookHash
                } else {
                    console.warn("Invalid Book Hash from data attribute:", bookHash);
                    alert("Некорректный идентификатор файла книги.");
                }
            });
        });
        
        // Назначаем обработчики для кликов по идентиконам (копирование хеша)
        document.querySelectorAll('.identicon-copy-btn').forEach(img => {
            img.addEventListener('click', function() {
                const fileHash = this.getAttribute('data-filehash');
                copyFileHashToClipboard(fileHash);
            });
        });

        // Назначаем обработчики для кнопок скачивания через I2P
        document.addEventListener('click', function(e) {
            // Проверяем, была ли нажата кнопка скачивания с I2P
            if (e.target.closest('.i2p-download-btn')) {
                e.preventDefault();
//                console.log("Обработчик нажатия кнопки скачивания сработал!");
                const button = e.target.closest('.i2p-download-btn');
                const fileHash = button.getAttribute('data-filehash');
                const title = button.getAttribute('data-title') || 'Книга'; // Используем 'Книга', если заголовок неизвестен
//                console.log("fileHash:", fileHash);
//                console.log("title:", title);

                downloadBookFromI2P(fileHash, title);
            }
        });


        // Обработчик отправки формы запроса
        const requestForm = document.getElementById('nostr-request-form'); // Убедитесь, что у формы есть этот ID в HTML
        if (requestForm) {
            requestForm.addEventListener('submit', function(e) {
                // Предотвращаем стандартное поведение отправки формы для показа сообщения
                // (настоящая отправка будет через fetch)
                e.preventDefault(); 
                
                // Получаем данные формы
                const formData = new FormData(this);
                
                showSuccessMessage('Отправляем запрос в сеть Nostr...');
                
                // Отправляем форму через fetch
                fetch('/request', {
                    method: 'POST',
                    body: formData,
                    cache: 'no-store'
                })
                .then(response => {
                    if (response.ok) {
                        // Успешная отправка
                        console.log("Запрос Nostr успешно отправлен");
                        showSuccessMessage('Запрос отправлен в сеть Nostr. Проверяем наличие быстрых ответов...');
                        
                        // --- ВАЖНО: Перенаправляем на /request с параметром для опроса ---
                        window.location.href = '/request?check_new=1';
                        // После этого выполнение скрипта на этой странице прекращается
                        
                    } else {
                        return response.text().then(text => {
                            throw new Error(text || `HTTP error! status: ${response.status}`);
                        });
                    }
                })
                .catch(error => {
                    console.error('Ошибка отправки запроса Nostr:', error);
                    alert('Ошибка отправки запроса: ' + (error.message || 'Неизвестная ошибка'));
                });
            });
        } else {
            console.log("Форма запроса Nostr не найдена на странице");
        }

        // Проверяем и запускаем опрос при загрузке страницы, если необходимо
        checkForNewResponsesOnPageLoad();

        //console.log("Скрипты страницы запросов Nostr инициализированы");
    });

    // Делаем некоторые функции доступными глобально, если это необходимо для обратной совместимости
    // (например, если они вызываются из inline-обработчиков, хотя их там нет)
    window.addToBlacklist = addToBlacklist;
    window.copyFileHashToClipboard = copyFileHashToClipboard;
    window.goToLocalBook = goToLocalBook;
    window.downloadBookFromI2P = downloadBookFromI2P; // Добавляем новую функцию в глобальный объект

})(); // Немедленно вызываемая функция (IIFE)