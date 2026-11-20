// web/static/scripts.js

// ============ Toast-уведомления ============

function showNotification(text, type = 'error', duration = 5000) {
    // Удаляем старые уведомления с тем же текстом (чтобы не дублировать)
    const existing = document.querySelector(`.toast-notification[data-text="${CSS.escape(text)}"]`);
    if (existing) {
        existing.remove();
    }

    const toast = document.createElement('div');
    toast.className = 'toast-notification';
    toast.setAttribute('data-text', text);
    toast.textContent = text;

    // Цвета по типу
    const colors = {
        error:   { bg: '#dc3545', border: '#b02a37' },
        warning: { bg: '#ffc107', border: '#cc9a06', text: '#212529' },
        success: { bg: '#28a745', border: '#1e7e34' },
        info:    { bg: '#17a2b8', border: '#117a8b' }
    };
    const c = colors[type] || colors.error;
    toast.style.cssText = `
        position: fixed;
        top: 20px;
        right: 20px;
        z-index: 99999;
        padding: 14px 20px;
        border-radius: 8px;
        color: ${c.text || '#fff'};
        background: ${c.bg};
        border-left: 4px solid ${c.border};
        box-shadow: 0 4px 12px rgba(0,0,0,0.3);
        font-size: 14px;
        font-weight: 500;
        max-width: 400px;
        word-wrap: break-word;
        opacity: 0;
        transform: translateX(100px);
        transition: all 0.3s ease;
    `;

    document.body.appendChild(toast);

    // Анимация появления
    requestAnimationFrame(() => {
        toast.style.opacity = '1';
        toast.style.transform = 'translateX(0)';
    });

    // Авто-удаление
    const remove = () => {
        toast.style.opacity = '0';
        toast.style.transform = 'translateX(100px)';
        setTimeout(() => toast.remove(), 300);
    };

    if (duration > 0) {
        setTimeout(remove, duration);
    }

    // Клик по уведомлению = закрыть
    toast.addEventListener('click', remove);
}

// ============ Утилиты ============

// Функция для отображения сообщений внутри форм
function showMessage(text, type, container) {
    if (container) {
        container.textContent = text;
        container.className = 'message';
        if (type === 'error') {
            container.classList.add('error-message');
        } else if (type === 'success') {
            container.classList.add('success-message');
        } else if (type === 'warning') {
            container.classList.add('warning-message');
        }
        container.style.display = 'block';
    }
}

// Универсальная обработка ответа сервера с rate limit
async function handleResponse(response, defaultError) {
    if (response.status === 429) {
        let data;
        try {
            data = await response.json();
        } catch (e) {
            data = { error: 'Слишком много запросов. Попробуйте позже.' };
        }
        showNotification(data.error || 'Слишком много запросов. Попробуйте позже.', 'warning', 6000);
        throw new Error(data.error || 'Rate limit');
    }
    if (!response.ok) {
        const text = await response.text().catch(() => defaultError);
        throw new Error(text || defaultError);
    }
    return response;
}

// ============ Модальное окно авторизации ============

function initAuthModal() {
    const authOverlay = document.getElementById('auth-overlay');
    if (!authOverlay || !document.getElementById('auth-modal-form')) return;

    const authForm = document.getElementById('auth-modal-form');
    const authCancelBtn = document.getElementById('auth-cancel-btn');
    const passwordInput = document.getElementById('modal-password');
    const errorMessage = document.getElementById('auth-error-message');

    function openAuthModal() {
        authOverlay.style.display = 'block';
        if (passwordInput) {
            setTimeout(() => passwordInput.focus(), 100);
        }
    }

    function closeAuthModal() {
        authOverlay.style.display = 'none';
        if (authForm) authForm.reset();
        if (errorMessage) {
            errorMessage.style.display = 'none';
            errorMessage.textContent = '';
        }
    }

    const authLink = document.querySelector('.header-actions .admin-link[href="/auth"]');
    if (authLink) {
        authLink.addEventListener('click', function(e) {
            e.preventDefault();
            openAuthModal();
        });
    }

    if (authForm) {
        authForm.addEventListener('submit', function(e) {
            e.preventDefault();

            const password = passwordInput ? passwordInput.value : '';
            if (!password) {
                if (errorMessage) {
                    errorMessage.textContent = 'Пожалуйста, введите пароль.';
                    errorMessage.style.display = 'block';
                    errorMessage.style.backgroundColor = '#f8d7da';
                    errorMessage.style.color = '#721c24';
                    errorMessage.style.border = '1px solid #f5c6cb';
                }
                return;
            }

            const formData = new FormData();
            formData.append('password', password);

            fetch('/auth', { method: 'POST', body: formData })
            .then(response => handleResponse(response, 'Ошибка авторизации'))
            .then(response => {
                window.location.href = '/';
            })
            .catch(error => {
                console.error('Ошибка авторизации:', error);
                // Не показываем toast для ошибок пароля — показываем в форме
                if (error.message === 'Rate limit') {
                    if (errorMessage) {
                        errorMessage.textContent = 'Слишком много попыток. Попробуйте через минуту.';
                        errorMessage.style.display = 'block';
                    }
                    return;
                }
                if (errorMessage) {
                    const errorMsg = error.message && error.message !== 'Unauthorized' ? error.message : 'Неверный пароль.';
                    errorMessage.textContent = errorMsg;
                    errorMessage.style.display = 'block';
                    errorMessage.style.backgroundColor = '#f8d7da';
                    errorMessage.style.color = '#721c24';
                    errorMessage.style.border = '1px solid #f5c6cb';
                }
                if (passwordInput) passwordInput.value = '';
            });
        });
    }

    if (authCancelBtn) {
        authCancelBtn.addEventListener('click', closeAuthModal);
    }

    authOverlay.addEventListener('click', function(e) {
        if (e.target === authOverlay) closeAuthModal();
    });

    document.addEventListener('keydown', function(e) {
        if (e.key === 'Escape' && authOverlay.style.display === 'block') {
            closeAuthModal();
        }
    });
}

// ============ Модальное окно загрузки ============

function initQuickUploadModal() {
    const quickUploadOverlay = document.getElementById('quick-upload-overlay');
    if (!quickUploadOverlay) return;

    const uploadLink = document.querySelector('.header-actions .admin-link[href="/upload"]');
    if (uploadLink) {
        uploadLink.addEventListener('click', function(e) {
            if (e.shiftKey || e.ctrlKey || e.metaKey) return;
            e.preventDefault();
            quickUploadOverlay.style.display = 'flex';
            initUploadModalForm();
        });
    }

    quickUploadOverlay.addEventListener('click', function(e) {
        if (e.target === quickUploadOverlay) {
            quickUploadOverlay.style.display = 'none';
        }
    });

    document.addEventListener('keydown', function(e) {
        if (e.key === 'Escape' && quickUploadOverlay && quickUploadOverlay.style.display !== 'none') {
            quickUploadOverlay.style.display = 'none';
        }
    });
}

function initUploadModalForm() {
    const uploadModalForm = document.getElementById('upload-modal-form');
    const uploadModalCancelBtn = document.getElementById('upload-modal-cancel-btn');
    const modalFileInput = document.getElementById('modal-book-file');
    const modalMessageDiv = document.getElementById('upload-modal-message');
    const modalProgressDiv = document.getElementById('upload-modal-progress');
    const uploadProgressInfo = document.getElementById('upload-progress-info');

    if (!uploadModalForm) {
        console.error("Форма модального окна загрузки не найдена!");
        return;
    }

    if (uploadModalForm.dataset.initialized === 'true') return;
    uploadModalForm.dataset.initialized = 'true';

    uploadModalForm.addEventListener('submit', function(e) {
        e.preventDefault();

        const files = modalFileInput ? modalFileInput.files : null;
        if (!files || files.length === 0) {
            showMessage('Пожалуйста, выберите файлы для загрузки.', 'error', modalMessageDiv);
            return;
        }

        if (modalMessageDiv) modalMessageDiv.style.display = 'none';
        if (modalProgressDiv) modalProgressDiv.style.display = 'block';
        if (uploadProgressInfo) uploadProgressInfo.innerHTML = '';

        const totalFiles = files.length;
        let completedFiles = 0;
        let failedFiles = 0;

        function updateProgress() {
            if (uploadProgressInfo) {
                uploadProgressInfo.innerHTML = `
                    <div style="margin-top: 10px; font-size: 14px;">
                        Обработано: ${completedFiles + failedFiles} из ${totalFiles}
                        ${failedFiles > 0 ? `<br><span style="color: #dc3545;">Ошибок: ${failedFiles}</span>` : ''}
                    </div>
                `;
            }
        }

        updateProgress();

        const promises = [];
        for (let i = 0; i < files.length; i++) {
            const file = files[i];
            const formData = new FormData();
            formData.append('book_file', file);

            const promise = fetch('/upload', { method: 'POST', body: formData })
            .then(response => handleResponse(response, `Ошибка загрузки файла ${file.name}`))
            .then(response => {
                completedFiles++;
                updateProgress();
                return response.text();
            })
            .catch(error => {
                completedFiles++; // всё равно считаем как обработанный
                failedFiles++;
                updateProgress();
                console.error(`Ошибка загрузки файла ${file.name}:`, error);
                // Не бросаем ошибку дальше — обрабатываем все файлы
            });

            promises.push(promise);
        }

        Promise.allSettled(promises).then(() => {
            if (modalProgressDiv) modalProgressDiv.style.display = 'none';

            if (failedFiles === 0) {
                showMessage(`Успешно загружено книг: ${completedFiles}`, 'success', modalMessageDiv);
            } else {
                showMessage(`Загружено: ${completedFiles - failedFiles}, Ошибок: ${failedFiles}`, 'warning', modalMessageDiv);
            }

            uploadModalForm.reset();

            setTimeout(() => {
                const quickUploadOverlay = document.getElementById('quick-upload-overlay');
                if (quickUploadOverlay) quickUploadOverlay.style.display = 'none';
                window.location.reload();
            }, 1500);
        });
    });

    if (uploadModalCancelBtn) {
        uploadModalCancelBtn.addEventListener('click', function() {
            const quickUploadOverlay = document.getElementById('quick-upload-overlay');
            if (quickUploadOverlay) quickUploadOverlay.style.display = 'none';
        });
    }
}

// ============ Модальное окно ревизии ============

function initRevisionModal() {
    const revisionOverlay = document.getElementById('revision-overlay');
    if (!revisionOverlay) return;

    const revisionLink = document.querySelector('.header-actions .admin-link[href="/revision"]');
    if (revisionLink) {
        revisionLink.addEventListener('click', function(e) {
            e.preventDefault();
            revisionOverlay.style.display = 'flex';
            initRevisionModalForm();
        });
    }

    document.addEventListener('keydown', function(e) {
        if (e.key === 'Escape' && revisionOverlay && revisionOverlay.style.display !== 'none') {
            revisionOverlay.style.display = 'none';
        }
    });
}

function initRevisionModalForm() {
    const revisionForm = document.getElementById('revision-form');
    const revisionCancelBtn = document.getElementById('revision-cancel');
    const revisionMessageDiv = document.getElementById('revision-message');
    const revisionProgressDiv = document.getElementById('revision-progress');
    const revisionProgressBar = document.getElementById('revision-progress-bar');
    const revisionProgressText = document.getElementById('revision-progress-text');
    const revisionOverlay = document.getElementById('revision-overlay');

    function showMessageInModal(text, type, container) {
        const msgContainer = container || revisionMessageDiv;
        if (msgContainer) {
            msgContainer.textContent = text;
            msgContainer.className = 'message';
            if (type === 'error') msgContainer.classList.add('error-message');
            else if (type === 'success') msgContainer.classList.add('success-message');
            else if (type === 'warning') msgContainer.classList.add('warning-message');
            msgContainer.style.display = 'block';
        }
    }

    if (!revisionForm) {
        console.error("Форма модального окна ревизии не найдена!");
        showMessageInModal("Не удалось инициализировать форму ревизии. Пожалуйста, перезагрузите страницу.", 'error', revisionMessageDiv);
        return;
    }

    function resetProgressBar() {
        if (revisionProgressBar) revisionProgressBar.style.width = '0%';
        if (revisionProgressText) revisionProgressText.textContent = 'Подготовка...';
    }

    function updateProgressBar(percent, text) {
        if (revisionProgressBar) {
            revisionProgressBar.style.width = Math.max(0, Math.min(100, percent)) + '%';
        }
        if (revisionProgressText) revisionProgressText.textContent = text;
    }

    // Удаляем предыдущие обработчики
    const newRevisionForm = revisionForm.cloneNode(true);
    revisionForm.parentNode.replaceChild(newRevisionForm, revisionForm);
    const freshRevisionForm = document.getElementById('revision-form');

    freshRevisionForm.addEventListener('submit', function(e) {
        e.preventDefault();

        if (freshRevisionForm) freshRevisionForm.style.display = 'none';
        if (revisionProgressDiv) revisionProgressDiv.style.display = 'block';
        if (revisionMessageDiv) revisionMessageDiv.style.display = 'none';

        resetProgressBar();
        updateProgressBar(0, 'Отправка запроса на сервер...');

        fetch('/revision', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' }
        })
        .then(response => handleResponse(response, 'Ошибка при запуске ревизии'))
        .then(response => response.json())
        .then(data => {
            updateProgressBar(5, 'Ревизия начата на сервере...');
            pollRevisionStatus();
            return data;
        })
        .catch(error => {
            console.error('Ошибка ревизии:', error);
            if (revisionProgressDiv) revisionProgressDiv.style.display = 'none';
            if (freshRevisionForm) freshRevisionForm.style.display = 'block';

            // Rate limit уже показан через toast в handleResponse
            if (error.message !== 'Rate limit') {
                showMessageInModal(`Ошибка при запуске ревизии: ${error.message || 'Неизвестная ошибка'}`, 'error', revisionMessageDiv);
            }
        });
    });

    if (revisionCancelBtn) {
        const newCancelBtn = revisionCancelBtn.cloneNode(true);
        revisionCancelBtn.parentNode.replaceChild(newCancelBtn, revisionCancelBtn);
        document.getElementById('revision-cancel').addEventListener('click', function() {
            if (revisionOverlay) revisionOverlay.style.display = 'none';
        });
    }

    if (revisionOverlay) {
        revisionOverlay.addEventListener('click', function(e) {
            if (e.target === revisionOverlay) revisionOverlay.style.display = 'none';
        });
    }
}

function pollRevisionStatus() {
    const interval = setInterval(() => {
        fetch('/revision/progress')
            .then(response => {
                if (!response.ok) throw new Error(`HTTP error! status: ${response.status}`);
                return response.json();
            })
            .then(data => {
                const revisionProgressBar = document.getElementById('revision-progress-bar');
                const revisionProgressText = document.getElementById('revision-progress-text');
                const revisionMessageDiv = document.getElementById('revision-message');
                const revisionProgressDiv = document.getElementById('revision-progress');
                const revisionOverlay = document.getElementById('revision-overlay');

                if (revisionProgressBar) revisionProgressBar.style.width = data.progress + '%';
                if (revisionProgressText) revisionProgressText.textContent = data.message;

                if (data.status === "completed") {
                    clearInterval(interval);
                    if (revisionMessageDiv) {
                        revisionMessageDiv.textContent = 'Ревизия успешно завершена!';
                        revisionMessageDiv.className = 'message success-message';
                        revisionMessageDiv.style.display = 'block';
                    }
                    if (revisionProgressDiv) revisionProgressDiv.style.display = 'none';

                    setTimeout(() => {
                        if (revisionOverlay) revisionOverlay.style.display = 'none';
                    }, 1000);

                } else if (data.status === "error") {
                    clearInterval(interval);
                    if (revisionMessageDiv) {
                        revisionMessageDiv.textContent = `Ошибка ревизии: ${data.error}`;
                        revisionMessageDiv.className = 'message error-message';
                        revisionMessageDiv.style.display = 'block';
                    }
                    if (revisionProgressDiv) revisionProgressDiv.style.display = 'none';
                    const revisionForm = document.getElementById('revision-form');
                    if (revisionForm) revisionForm.style.display = 'block';
                }
            })
            .catch(error => {
                console.error('Ошибка при получении статуса ревизии:', error);
                clearInterval(interval);
            });
    }, 1000);
}

// ============ Инициализация ============

document.addEventListener('DOMContentLoaded', function() {
    initAuthModal();
    initQuickUploadModal();
    initRevisionModal();
});
